package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"gitserver/internal/utils"
)

// Limits apply to the new objects in a pack, independent of history size.
const (
	maxWire    = 16 << 20
	maxRaw     = 8 << 20
	maxObjects = 8192
)

type pack struct {
	Base    string            `json:"base,omitempty"`
	Have    []string          `json:"have,omitempty"`
	Branch  string            `json:"branch"`
	Tip     string            `json:"tip,omitempty"`
	Objects map[string][]byte `json:"objects,omitempty"`
}

func makePack(branch, id string, g graph) (pack, error) {
	return deltaPack(branch, id, g, "")
}

func deltaPack(branch, id string, g graph, base string) (pack, error) {
	if !g.contains(base) {
		return pack{}, fmt.Errorf("remote is ahead or divergent, pull first")
	}
	known, err := local.ancestry(base)
	if err != nil {
		return pack{}, err
	}
	skip := known.objects()
	p := pack{Branch: branch, Tip: id, Base: base, Objects: make(map[string][]byte)}
	size := 0
	add := func(id string) error {
		if _, ok := p.Objects[id]; ok || skip[id] {
			return nil
		}
		if len(p.Objects) >= maxObjects {
			return fmt.Errorf("too many objects for HTTPS transfer")
		}
		info, err := os.Lstat(filepath.Join(objects, id))
		if err != nil {
			return err
		}
		if info.Size() > int64(maxRaw-size) {
			return fmt.Errorf("history exceeds HTTPS transfer limit")
		}
		b, err := readObject(id)
		if err != nil {
			return err
		}
		if len(b) > maxRaw-size {
			return fmt.Errorf("delta exceeds HTTPS transfer limit")
		}
		size += len(b)
		p.Objects[id] = b
		return nil
	}
	for id, c := range g.commits {
		if err := add(id); err != nil {
			return pack{}, err
		}
		for _, blob := range c.Files {
			if err := add(blob); err != nil {
				return pack{}, err
			}
		}
	}
	return p, nil
}

// Quarantine received objects. No incoming path is used as a disk path.
// A delta may reference only objects reachable from an agreed local tip.
// Never let the sender borrow arbitrary staged or otherwise private data.
func (p pack) importInto(push bool) error {
	if !branchName.MatchString(p.Branch) || len(p.Objects) > maxObjects {
		return fmt.Errorf("invalid pack")
	}
	if p.Tip == "" && p.Base == "" && !push && len(p.Objects) == 0 {
		return nil
	}
	if !objectID.MatchString(p.Tip) {
		return fmt.Errorf("invalid remote tip")
	}
	if p.Base != "" && push {
		current, err := branchTip(p.Branch)
		if err != nil || current != p.Base {
			return fmt.Errorf("remote branch changed")
		}
	}
	base, err := local.ancestry(p.Base)
	if err != nil {
		return err
	}
	allowed := base.objects()
	root, err := os.MkdirTemp(store, "incoming-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	src := repository(root)
	if err := os.MkdirAll(src.path(objects), 0700); err != nil {
		return err
	}
	size := 0
	for id, data := range p.Objects {
		size += len(data)
		if size > maxRaw || !objectID.MatchString(id) || utils.GenerateHash(string(data)) != id {
			return fmt.Errorf("invalid or oversized object pack")
		}
		if err := os.WriteFile(src.path(filepath.Join(objects, id)), data, 0600); err != nil {
			return err
		}
	}
	g, err := walkCommits(func(id string) (commit, error) {
		if c, ok := base.commits[id]; ok {
			return c, nil
		}
		return src.readCommit(id)
	}, p.Tip)
	if err != nil {
		return err
	}
	if !g.contains(p.Base) {
		return fmt.Errorf("delta did not extend base")
	}
	for _, c := range g.commits {
		for _, blob := range c.Files {
			if _, ok := p.Objects[blob]; !ok && !allowed[blob] {
				return fmt.Errorf("missing remote file object")
			}
		}
	}
	if push {
		return receivePush(src, local, p.Branch, p.Tip, g)
	}
	return copyHistory(src, local, g)
}

func tlsIdentity(server bool) (*tls.Config, error) {
	ca, cert, key := os.Getenv("GITSERVER_CA"), os.Getenv("GITSERVER_CERT"), os.Getenv("GITSERVER_KEY")
	if ca == "" || cert == "" || key == "" {
		return nil, fmt.Errorf("set GITSERVER_CA, GITSERVER_CERT and GITSERVER_KEY to PEM file paths")
	}
	pem, err := os.ReadFile(ca)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("invalid CA bundle")
	}
	identity, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{identity}}
	if server {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = roots
	} else {
		cfg.RootCAs = roots
	}
	return cfg, nil
}

func receive(r io.Reader) (pack, error) {
	var p pack
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return pack{}, err
	}
	if d.Decode(new(any)) != io.EOF || !branchName.MatchString(p.Branch) || len(p.Have) > 64 || (p.Base != "" && !objectID.MatchString(p.Base)) {
		return pack{}, fmt.Errorf("invalid transfer")
	}
	return p, nil
}

var errLegacy = errors.New("peer requires full pack")

func exchange(address, action string, p pack) (pack, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return pack{}, fmt.Errorf("network remote must be https://host[:port]")
	}
	if !branchName.MatchString(p.Branch) {
		return pack{}, fmt.Errorf("invalid branch")
	}
	cfg, err := tlsIdentity(false)
	if err != nil {
		return pack{}, err
	}
	client := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: cfg, DisableCompression: true},
		Timeout:       45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	data, err := json.Marshal(p)
	if err != nil {
		return pack{}, err
	}
	u.Path = "/v1/" + action
	resp, err := client.Post(u.String(), "application/json", bytes.NewReader(data))
	if err != nil {
		return pack{}, err
	}
	defer resp.Body.Close()
	if action == "tip" && resp.StatusCode == 404 || action == "pull" && len(p.Have) > 0 && resp.StatusCode == 400 {
		return pack{}, errLegacy
	}
	if resp.StatusCode == http.StatusConflict {
		return pack{}, fmt.Errorf("push rejected: check the remote branch, pending changes and lock, then pull first")
	}
	if resp.StatusCode != http.StatusOK {
		return pack{}, fmt.Errorf("remote refused %s: %s", action, resp.Status)
	}
	result, err := receive(http.MaxBytesReader(nil, resp.Body, maxWire))
	if err != nil {
		return pack{}, err
	}
	if result.Branch != p.Branch {
		return pack{}, fmt.Errorf("response branch mismatch")
	}
	return result, nil
}

func pushHTTPS(address, branch, id string, g graph) error {
	remote, err := exchange(address, "tip", pack{Branch: branch})
	if err != nil && !errors.Is(err, errLegacy) {
		return err
	}
	p, err := deltaPack(branch, id, g, remote.Tip)
	if err != nil {
		return err
	}
	reply, err := exchange(address, "push", p)
	if err != nil {
		return err
	}
	if reply.Tip != id {
		return fmt.Errorf("unexpected remote receipt")
	}
	return nil
}

func pullHTTPS(address, branch string) (string, error) {
	_, id, _, err := currentCommit()
	if err != nil {
		return "", err
	}
	g, err := local.ancestry(id)
	if err != nil {
		return "", err
	}
	// Offer recent commits, then sample backwards exponentially.
	var have []string
	for i, step := 0, 1; i < len(g.order) && len(have) < 64; i += step {
		have = append(have, g.order[i])
		if i >= 16 {
			step *= 2
		}
	}
	p, err := exchange(address, "pull", pack{Branch: branch, Have: have})
	if errors.Is(err, errLegacy) {
		p, err = exchange(address, "pull", pack{Branch: branch})
	}
	if p.Base != "" && !slices.Contains(have, p.Base) {
		return "", fmt.Errorf("unexpected delta base")
	}
	if err != nil {
		return "", err
	}
	if err := p.importInto(false); err != nil {
		return "", err
	}
	return p.Tip, nil
}

// Pin a single leaf in addition to the verified client CA. Never use a
// client-provided name or protocol header for write authorization.
func writerCertificate() (*x509.Certificate, error) {
	return readLeaf(os.Getenv("GITSERVER_WRITER_CERT"))
}

func readLeaf(path string) (*x509.Certificate, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("certificate file must contain a single PEM client certificate")
	}
	writer, err := x509.ParseCertificate(block.Bytes)
	if err != nil || writer.IsCA {
		return nil, fmt.Errorf("certificate file must name a client leaf certificate")
	}
	return writer, nil
}

func handleSync(w http.ResponseWriter, r *http.Request, writer *x509.Certificate, readOnly bool) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "certificate required", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost || (r.URL.Path != "/v1/push" && r.URL.Path != "/v1/pull" && r.URL.Path != "/v1/tip") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/v1/push" && (readOnly || (writer != nil && !writer.Equal(r.TLS.PeerCertificates[0]))) {
		http.Error(w, "read-only client", http.StatusForbidden)
		return
	}
	p, err := receive(http.MaxBytesReader(w, r.Body, maxWire))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if _, err := currentBranch(); err != nil {
		http.Error(w, "repository unavailable", http.StatusServiceUnavailable)
		return
	}
	var reply pack
	if r.URL.Path == "/v1/push" {
		if err := p.importInto(true); err != nil {
			http.Error(w, "push rejected", http.StatusConflict)
			return
		}
		reply = pack{Branch: p.Branch, Tip: p.Tip}
	} else {
		id, err := branchTip(p.Branch)
		if r.URL.Path == "/v1/tip" && (err == nil || os.IsNotExist(err)) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(pack{Branch: p.Branch, Tip: id})
			return
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		g, err := local.ancestry(id)
		if err != nil {
			http.Error(w, "history unavailable", http.StatusInternalServerError)
			return
		}
		base := ""
		for _, candidate := range p.Have {
			if candidate != "" && g.contains(candidate) {
				base = candidate
				break
			}
		}
		reply, err = deltaPack(p.Branch, id, g, base)
		if err != nil {
			http.Error(w, "pack unavailable", http.StatusUnprocessableEntity)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(reply)
}

func Serve(address string) error { return ServePeer(address, false) }

func ServePeer(address string, readOnly bool) error {
	writer, err := writerCertificate()
	if err != nil {
		return err
	}
	if _, err := currentBranch(); err != nil {
		return err
	}
	cfg, err := tlsIdentity(true)
	if err != nil {
		return err
	}
	// Bound concurrent in-memory packs. A busy peer may retry.
	slots := make(chan struct{}, 2)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			handleSync(w, r, writer, readOnly)
		default:
			http.Error(w, "busy", http.StatusServiceUnavailable)
		}
	})
	return serveMTLS(address, "", cfg, handler, 30*time.Second, 45*time.Second)
}

func serveMTLS(address, suffix string, cfg *tls.Config, handler http.Handler, read, write time.Duration) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{TLSConfig: cfg, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: read, WriteTimeout: write, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	fmt.Printf("https://%s%s\n", listener.Addr(), suffix)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop()
		drain, cancel := context.WithTimeout(context.Background(), write)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}
