package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Use the stock Git client (including libcurl and pack negotiation) and a
// separate CLI process. No fixture keys, system identity or remote service.
func TestNativeGitHTTPS(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git CLI unavailable")
	}
	bin := buildCLI(t)
	server, writer, reader, _ := identities(t)
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	var env []string
	for _, item := range os.Environ() {
		name := strings.ToUpper(item)
		if !strings.HasPrefix(name, "GIT_") && !strings.HasPrefix(name, "GITSERVER_") {
			env = append(env, item)
		}
	}
	env = append(env, "HOME="+root, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
	call := func(t *testing.T, dir string, identity []string, accept bool, args ...string) string {
		t.Helper()
		opts := []string{"-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false"}
		cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
		cmd.Dir = dir
		cmd.Env = env
		if identity != nil {
			cmd.Env = append(cmd.Env, "GIT_SSL_CAINFO="+strings.TrimPrefix(identity[0], "GITSERVER_CA="))
			if len(identity) > 1 {
				cmd.Env = append(cmd.Env, "GIT_SSL_CERT="+strings.TrimPrefix(identity[1], "GITSERVER_CERT="), "GIT_SSL_KEY="+strings.TrimPrefix(identity[2], "GITSERVER_KEY="))
			}
		}
		out, err := cmd.CombinedOutput()
		if accept != (err == nil) || ctx.Err() != nil {
			t.Fatalf("git %v in %s: %v: %s", args, dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	serve := func(t *testing.T, repo string, enableWrites bool) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, "git-serve", repo, "127.0.0.1:0")
		cmd.Dir = root
		cmd.Env = append(env, server...)
		if enableWrites {
			cmd.Env = append(cmd.Env, "GITSERVER_WRITER_CERT="+strings.TrimPrefix(writer[1], "GITSERVER_CERT="))
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		cmd.Stderr = &logs
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if runtime.GOOS == "windows" {
				cmd.Process.Kill()
			} else {
				cmd.Process.Signal(os.Interrupt)
			}
			if err := cmd.Wait(); (err != nil && runtime.GOOS != "windows") || strings.Contains(logs.String(), "WARNING: DATA RACE") {
				t.Errorf("server exit: %v: %s", err, logs.String())
			}
		})
		url, err := bufio.NewReader(out).ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(url)
	}
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			bare := filepath.Join(dir, "storage with spaces.git")
			call(t, dir, nil, true, "init", "--bare", "-b", "main", "--object-format="+format, bare)
			call(t, bare, nil, true, "config", "receive.hideRefs", "refs/heads/private")
			remote := serve(t, bare, true)
			readOnly := serve(t, bare, false)
			call(t, dir, reader[:1], false, "ls-remote", remote)
			call(t, dir, writer, false, "ls-remote", remote+"/other.git")
			call(t, dir, nil, true, "init", "-b", "main", "--object-format="+format)
			// A large random blob forces a chunked request with stock Git.
			contents := make([]byte, 1250000)
			if _, err := rand.Read(contents); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "data"), contents, 0600); err != nil {
				t.Fatal(err)
			}
			call(t, dir, nil, true, "add", "data")
			call(t, dir, nil, true, "commit", "-m", "base")
			call(t, dir, reader, false, "push", remote, "main")
			call(t, dir, writer, false, "push", readOnly, "main")
			call(t, bare, nil, false, "show-ref", "--verify", "refs/heads/main")
			call(t, dir, writer, true, "push", remote, "main")
			clone := t.TempDir()
			call(t, dir, reader, true, "clone", readOnly, clone)
			data, err := os.ReadFile(filepath.Join(clone, "data"))
			if err != nil || !bytes.Equal(data, contents) {
				t.Fatal("clone did not match the source", err)
			}
			call(t, dir, nil, true, "commit", "--allow-empty", "-m", "second")
			tip := call(t, dir, nil, true, "rev-parse", "HEAD")
			call(t, dir, writer, true, "push", "--atomic", remote, "main", "HEAD:refs/heads/topic/demo")
			call(t, clone, reader, true, "-c", "protocol.version=0", "fetch", remote, "main")
			if call(t, clone, nil, true, "rev-parse", "FETCH_HEAD") != tip {
				t.Fatal("fetch lost the branch tip")
			}
			call(t, dir, writer, false, "push", "--force", remote, "HEAD^:refs/heads/main")
			call(t, dir, writer, false, "push", remote, ":refs/heads/topic/demo")
			call(t, dir, writer, false, "push", remote, "HEAD:refs/tags/forbidden")
			call(t, dir, writer, false, "push", remote, "HEAD:refs/heads/private")
			call(t, dir, writer, false, "push", "--atomic", remote, "HEAD:refs/heads/rejected", "HEAD:refs/notes/forbidden")
			for _, ref := range []string{"refs/tags/forbidden", "refs/notes/forbidden", "refs/heads/rejected", "refs/heads/private"} {
				call(t, bare, nil, false, "show-ref", "--verify", ref)
			}
			for _, ref := range []string{"main", "topic/demo"} {
				if call(t, bare, nil, true, "rev-parse", ref) != tip {
					t.Fatal("rejected push changed a ref")
				}
			}
			call(t, bare, nil, true, "fsck", "--strict")
		})
	}
}
