package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

type hostConfig struct {
	HTTPS   string `json:"https"`
	SSH     string `json:"ssh"`
	HostKey string `json:"host_key"`
	Workers int    `json:"workers"`
	Users   []struct {
		Name        string `json:"name"`
		Certificate string `json:"certificate"`
		SSHKey      string `json:"ssh_key"`
		Metrics     bool   `json:"metrics"`
	} `json:"users"`
	Repositories []struct {
		Name    string   `json:"name"`
		Path    string   `json:"path"`
		Readers []string `json:"readers"`
		Writers []string `json:"writers"`
	} `json:"repositories"`
}

type permission uint8

const (
	denied permission = iota
	canRead
	canWrite
)

type hostedRepo struct {
	gitRepo
	access map[string]permission
}
type host struct {
	cfg          hostConfig
	repos        map[string]hostedRepo
	certs        map[string]string
	users        map[string]bool // named principals and their monitoring permission
	sshConfig    *ssh.ServerConfig
	slots, queue chan struct{}
	stats        observations
}

var slug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

func loadHost(file string) (*host, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var c hostConfig
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("unexpected trailing configuration")
	}
	if c.HTTPS == "" {
		c.HTTPS = "127.0.0.1:9443"
	}
	if c.Workers == 0 {
		c.Workers = 16
	}
	if c.Workers < 1 || c.Workers > 128 || len(c.Repositories) == 0 || len(c.Users) == 0 {
		return nil, fmt.Errorf("require users, repositories and 1–128 workers")
	}
	if _, err := net.ResolveTCPAddr("tcp", c.HTTPS); err != nil {
		return nil, err
	}
	h := &host{
		cfg:   c,
		repos: map[string]hostedRepo{},
		certs: map[string]string{},
		users: map[string]bool{},
		slots: make(chan struct{}, c.Workers),
		queue: make(chan struct{}, c.Workers*8),
	}
	keys := map[string]string{}
	for _, u := range c.Users {
		if _, exists := h.users[u.Name]; exists || !slug.MatchString(u.Name) || (u.Certificate == "" && u.SSHKey == "") || (u.Metrics && u.Certificate == "") {
			return nil, fmt.Errorf("invalid or duplicate user %q", u.Name)
		}
		h.users[u.Name] = u.Metrics
		if u.Certificate != "" {
			leaf, err := readLeaf(u.Certificate)
			if err != nil {
				return nil, err
			}
			if h.certs[string(leaf.Raw)] != "" {
				return nil, fmt.Errorf("duplicate client certificate")
			}
			h.certs[string(leaf.Raw)] = u.Name
		}
		if u.SSHKey != "" {
			b, err := os.ReadFile(u.SSHKey)
			if err != nil {
				return nil, err
			}
			k, _, opts, rest, err := ssh.ParseAuthorizedKey(b)
			if err != nil || len(rest) != 0 || len(opts) != 0 || keys[string(k.Marshal())] != "" {
				return nil, fmt.Errorf("expected one distinct public key for %s", u.Name)
			}
			keys[string(k.Marshal())] = u.Name
		}
	}
	if len(h.certs) == 0 {
		return nil, fmt.Errorf("HTTPS needs a configured client certificate")
	}
	if c.SSH != "" || c.HostKey != "" || len(keys) > 0 {
		if c.SSH == "" || c.HostKey == "" || len(keys) == 0 {
			return nil, fmt.Errorf("SSH requires ssh, host_key and a user public key")
		}
		if _, err := net.ResolveTCPAddr("tcp", c.SSH); err != nil {
			return nil, err
		}
		h.sshConfig, err = newSSHConfig(c.HostKey, keys)
		if err != nil {
			return nil, err
		}
	}
	paths := map[string]bool{}
	for _, r := range c.Repositories {
		if _, dup := h.repos[r.Name]; dup || !slug.MatchString(r.Name) || !filepath.IsAbs(r.Path) {
			return nil, fmt.Errorf("require unique repository name and absolute path for %q", r.Name)
		}
		g, _, err := openGit(r.Path, "main", true)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		if paths[g.dir] {
			return nil, fmt.Errorf("duplicate repository path")
		}
		paths[g.dir] = true
		if len(r.Writers) > 0 {
			if err := g.validateWrites(); err != nil {
				return nil, err
			}
		}
		access := map[string]permission{}
		for level, list := range map[permission][]string{canRead: r.Readers, canWrite: r.Writers} {
			for _, name := range list {
				if _, ok := h.users[name]; !ok || access[name] != denied {
					return nil, fmt.Errorf("unknown or duplicate user %q on %s", name, r.Name)
				}
				access[name] = level
			}
		}
		if len(access) == 0 {
			return nil, fmt.Errorf("no users on %s", r.Name)
		}
		h.repos[r.Name] = hostedRepo{g, access}
	}
	return h, nil
}

func acquireSlot(ctx context.Context, slots chan struct{}) bool {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case slots <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}

func (h *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "certificate required", 401)
		return
	}
	leaf := r.TLS.PeerCertificates[0]
	user := h.certs[string(leaf.Raw)]
	if user == "" {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/healthz" {
		io.WriteString(w, "ok\n")
		return
	}
	if r.Method == "GET" && r.URL.Path == "/readyz" {
		for _, repo := range h.repos {
			info, err := os.Stat(filepath.Join(repo.dir, "objects"))
			if err != nil || !info.IsDir() {
				http.Error(w, "repository unavailable", 503)
				return
			}
			if _, err := os.Stat(filepath.Join(repo.dir, "HEAD")); err != nil {
				http.Error(w, "repository unavailable", 503)
				return
			}
		}
		io.WriteString(w, "ready\n")
		return
	}
	if r.Method == "GET" && r.URL.Path == "/metrics" {
		if !h.users[user] {
			http.Error(w, "forbidden", 403)
			return
		}
		h.stats.metrics(w, len(h.slots), cap(h.slots))
		return
	}
	name, route, ok := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), ".git/")
	repo, found := h.repos[name]
	if !ok || !found || repo.access[user] == denied {
		http.NotFound(w, r)
		return
	}
	op := "fetch"
	if route == "git-receive-pack" || r.URL.RawQuery == "service=git-receive-pack" {
		op = "push"
	}
	if route == "info/refs" {
		op = "advertise"
	}
	ctx, finish := h.stats.start(r.Context(), "https", op, name, r.Header)
	out := &statusWriter{ResponseWriter: w, status: 200}
	defer func() {
		if v := recover(); v != nil {
			finish(500)
			panic(v)
		}
		finish(out.status)
	}()
	select {
	case h.queue <- struct{}{}:
		defer func() { <-h.queue }()
	default:
		out.Header().Set("Retry-After", "2")
		http.Error(out, "busy", 503)
		return
	}
	handler := gitHTTP{repo: repo.gitRepo, slots: h.slots, queued: true}
	if repo.access[user] == canWrite {
		handler.writer = leaf
	}
	req := r.Clone(ctx)
	req.URL.Path = gitMount + "/" + route
	req.URL.RawPath = ""
	handler.ServeHTTP(out, req)
}

// Host never derives a disk path or a command line from an incoming URL.
func Host(file string, check bool) error {
	h, err := loadHost(file)
	if err != nil {
		return err
	}
	cfg, err := tlsIdentity(true)
	if err != nil {
		return err
	}
	for raw, name := range h.certs {
		if err := verifyClient(raw, cfg); err != nil {
			return fmt.Errorf("user %s: %w", name, err)
		}
	}
	stopTrace, err := h.stats.init()
	if err != nil {
		return err
	}
	defer stopTrace()
	if check {
		fmt.Println("Configuration OK")
		return nil
	}
	https, err := net.Listen("tcp", h.cfg.HTTPS)
	if err != nil {
		return err
	}
	defer https.Close()
	var ss net.Listener
	if h.sshConfig != nil {
		ss, err = net.Listen("tcp", h.cfg.SSH)
		if err != nil {
			return err
		}
		defer ss.Close()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{TLSConfig: cfg, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 5 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 2)
	var wg sync.WaitGroup
	if ss != nil {
		wg.Add(1)
		go func() { defer wg.Done(); done <- h.listenSSH(ss) }()
	}
	go func() { done <- srv.ServeTLS(https, "", "") }()
	fmt.Printf("https://%s\n", https.Addr())
	if ss != nil {
		fmt.Printf("ssh://%s\n", ss.Addr())
	}
	select {
	case <-ctx.Done():
	case err = <-done:
	}
	if ss != nil {
		ss.Close()
	}
	drain, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if e := srv.Shutdown(drain); e != nil {
		srv.Close()
		log.Printf("drain: %v", e)
		if err == nil {
			err = e
		}
	}
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func verifyClient(raw string, cfg *tls.Config) error {
	cert, err := x509.ParseCertificate([]byte(raw))
	if err != nil {
		return err
	}
	_, err = cert.Verify(x509.VerifyOptions{Roots: cfg.ClientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err
}
