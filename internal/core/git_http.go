package core

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	gitMount       = "/repo.git"
	maxNegotiation = 4 << 20
	maxPush        = 128 << 20
)

// One explicitly selected repository per handler. Neither the filesystem
// path nor the name of an executable ever comes from the request.
type gitHTTP struct {
	repo   gitRepo
	writer *x509.Certificate
	queued bool
	slots  chan struct{}
}

func ServeGit(path, address string) error {
	g, _, err := openGit(path, "main", true)
	if err != nil {
		return err
	}
	cfg, err := tlsIdentity(true)
	if err != nil {
		return err
	}
	writer, err := writerCertificate()
	if err != nil {
		return err
	}
	h := &gitHTTP{repo: g, writer: writer, slots: make(chan struct{}, 4)}
	if writer != nil {
		if err := g.validateWrites(); err != nil {
			return err
		}
	}
	return serveMTLS(address, gitMount, cfg, h, 2*time.Minute, 5*time.Minute)
}

func (g gitRepo) validateWrites() error {
	// A local symbolic branch could otherwise redirect a push to a
	// different namespace. Network clients cannot create symbolic refs.
	syms, err := g.command(nil, 1<<20, "for-each-ref", "--format=%(symref)", "refs/heads/")
	if err != nil || len(bytes.TrimSpace(syms)) != 0 {
		return fmt.Errorf("cannot enable pushes without verifying all branches are direct refs")
	}
	return nil
}

func (h *gitHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "client certificate required", http.StatusUnauthorized)
		return
	}
	var service string
	advertise := r.Method == http.MethodGet
	switch {
	case advertise && r.URL.EscapedPath() == gitMount+"/info/refs":
		var ok bool
		service, ok = strings.CutPrefix(r.URL.RawQuery, "service=")
		if !ok {
			http.NotFound(w, r)
			return
		}
	case r.Method == http.MethodPost && r.URL.RawQuery == "" && strings.HasPrefix(r.URL.EscapedPath(), gitMount+"/"):
		service = strings.TrimPrefix(r.URL.EscapedPath(), gitMount+"/")
	default:
		http.NotFound(w, r)
		return
	}
	if service != "git-upload-pack" && service != "git-receive-pack" {
		http.NotFound(w, r)
		return
	}
	push := service == "git-receive-pack"
	if push && (h.writer == nil || !h.writer.Equal(r.TLS.PeerCertificates[0])) {
		http.Error(w, "read-only client", http.StatusForbidden)
		return
	}
	if h.queued {
		if !acquireSlot(r.Context(), h.slots) {
			w.Header().Set("Retry-After", "2")
			http.Error(w, "busy", 503)
			return
		}
	} else {
		select {
		case h.slots <- struct{}{}:
		default:
			w.Header().Set("Retry-After", "2")
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
	}
	defer func() { <-h.slots }()
	var body io.Reader
	if !advertise {
		if r.Header.Get("Content-Type") != "application/x-"+service+"-request" {
			http.Error(w, "invalid request type", http.StatusUnsupportedMediaType)
			return
		}
		limit := int64(maxNegotiation)
		if push {
			limit = maxPush
		}
		// Small uncompressed fetch negotiations are common. Avoid creating
		// a temporary file for every ls-refs without buffering a push.
		if !push && r.ContentLength > 0 && r.ContentLength <= 64<<10 && r.Header.Get("Content-Encoding") == "" {
			data, err := io.ReadAll(io.LimitReader(r.Body, r.ContentLength+1))
			if err != nil || int64(len(data)) != r.ContentLength {
				http.Error(w, "invalid body", 400)
				return
			}
			body = bytes.NewReader(data)
		} else {
			file, status := readGitRequest(w, r, limit)
			if status != 0 {
				http.Error(w, http.StatusText(status), status)
				return
			}
			defer removeGitRequest(file)
			if push && !h.repo.branchUpdates(io.NewSectionReader(file, 0, 1<<20)) {
				http.Error(w, "expected non-deleting branch updates", http.StatusForbidden)
				return
			}
			body = file
		}
	}
	version2 := !push && r.Header.Get("Git-Protocol") == "version=2"
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	cmd := h.command(ctx, push, advertise, version2)
	if body != nil {
		cmd.Stdin = body
	}
	kind := "result"
	if advertise {
		kind = "advertisement"
	}
	w.Header().Set("Content-Type", "application/x-"+service+"-"+kind)
	output := &gitResponse{ResponseWriter: w}
	if advertise && !version2 {
		output.prelude = "# service=" + service + "\n"
	}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		log.Printf("Git %s failed: %v", service, err)
		if output.started {
			// A partial pack cannot be followed by an HTTP error message.
			panic(http.ErrAbortHandler)
		}
		w.Header().Del("Content-Type")
		http.Error(w, "Git service unavailable", http.StatusBadGateway)
	}
}

// Git can apply permitted updates alongside a hidden ref even when the
// client requested an atomic push. Check the complete command list before
// handing the unmodified request to receive-pack. It still validates ref
// names, old tips, object connectivity, fast-forwards and the pack itself.
func (g gitRepo) branchUpdates(src io.Reader) bool {
	return g.checkUpdates(bufio.NewReader(src), true)
}

func (g gitRepo) checkUpdates(in *bufio.Reader, allowProbe bool) bool {
	var prefix [4]byte
	var packet [65516]byte
	seen := map[string]bool{}
	for {
		if _, err := io.ReadFull(in, prefix[:]); err != nil {
			return false
		}
		size, err := strconv.ParseUint(string(prefix[:]), 16, 16)
		if err != nil {
			return false
		}
		if size == 0 {
			if len(seen) > 0 {
				return true
			}
			// Git probes authentication before a chunked push with a
			// single flush packet and no command list.
			if !allowProbe {
				return false
			}
			_, err := in.ReadByte()
			return err == io.EOF
		}
		if size <= 4 || size > uint64(len(packet)+4) || len(seen) >= 256 {
			return false
		}
		line := packet[:size-4]
		if _, err := io.ReadFull(in, line); err != nil {
			return false
		}
		command, _, hasCapabilities := strings.Cut(string(line), "\x00")
		if hasCapabilities && len(seen) > 0 {
			return false
		}
		old, rest, _ := strings.Cut(command, " ")
		next, ref, _ := strings.Cut(rest, " ")
		ref = strings.TrimSuffix(ref, "\n")
		if !g.validID(old) || !g.validID(next) || strings.Trim(next, "0") == "" ||
			!strings.HasPrefix(ref, "refs/heads/") || ref == "refs/heads/" || strings.ContainsAny(ref, " \n\r\t") || seen[ref] {
			return false
		}
		seen[ref] = true
	}
}

// Apply limits before Git can change refs, including when the client sends
// chunked or gzip-encoded input. Spool pushes to private disk, never the heap.
func readGitRequest(w http.ResponseWriter, r *http.Request, limit int64) (*os.File, int) {
	if r.ContentLength > limit {
		return nil, http.StatusRequestEntityTooLarge
	}
	var src io.Reader = http.MaxBytesReader(w, r.Body, limit)
	switch r.Header.Get("Content-Encoding") {
	case "", "identity":
	case "gzip":
		z, err := gzip.NewReader(src)
		if err != nil {
			return nil, http.StatusBadRequest
		}
		defer z.Close()
		src = z
	default:
		return nil, http.StatusUnsupportedMediaType
	}
	f, err := os.CreateTemp("", "gitserver-rpc-*")
	if err != nil {
		return nil, http.StatusInternalServerError
	}
	n, err := io.Copy(f, io.LimitReader(src, limit+1))
	var tooLarge *http.MaxBytesError
	if n > limit || errors.As(err, &tooLarge) {
		removeGitRequest(f)
		return nil, http.StatusRequestEntityTooLarge
	}
	if err != nil || n == 0 {
		removeGitRequest(f)
		var diskError *os.PathError
		if errors.As(err, &diskError) {
			return nil, http.StatusInternalServerError
		}
		return nil, http.StatusBadRequest
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		removeGitRequest(f)
		return nil, http.StatusInternalServerError
	}
	return f, 0
}

func removeGitRequest(f *os.File) {
	f.Close()
	os.Remove(f.Name())
}

func (h *gitHTTP) command(ctx context.Context, push, advertise, version2 bool) *exec.Cmd {
	return h.repo.rpc(ctx, push, advertise, version2, true)
}

func (g gitRepo) rpc(ctx context.Context, push, advertise, version2, stateless bool) *exec.Cmd {
	args := []string{"--no-replace-objects", "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "protocol.allow=never", "-c", "pack.threads=2"}
	if push {
		// Keep repository-specific receive.hideRefs rules intact. Git
		// independently enforces ancestry and object integrity checks.
		args = append(args, "-c", "receive.denyDeletes=true", "-c", "receive.denyNonFastForwards=true",
			"-c", "receive.fsckObjects=true",
			"-c", fmt.Sprintf("receive.maxInputSize=%d", maxPush), "receive-pack")
	} else {
		args = append(args, "upload-pack")
	}
	if stateless {
		args = append(args, "--stateless-rpc")
	}
	if advertise {
		args = append(args, "--advertise-refs")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, g.dir)...)
	cmd.Dir = g.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if version2 {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL=version=2")
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// Delay the v0 announcement until Git actually produces output. Protocol v2
// starts directly with the version packet. Stream the pack in either case.
type gitResponse struct {
	http.ResponseWriter
	prelude string
	started bool
}

func (w *gitResponse) Write(p []byte) (int, error) {
	if !w.started {
		w.started = true
		if w.prelude != "" {
			if _, err := fmt.Fprintf(w.ResponseWriter, "%04x%s0000", len(w.prelude)+4, w.prelude); err != nil {
				return 0, err
			}
		}
	}
	return w.ResponseWriter.Write(p)
}
