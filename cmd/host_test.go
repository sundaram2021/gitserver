package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestHostGitClients(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH command quoting")
	}
	for _, tool := range []string{"git", "ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool)
		}
	}
	bin := buildCLI(t)
	dir := t.TempDir()
	server, alice, bob, roots := identities(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var env []string
	for _, pair := range os.Environ() {
		if !strings.HasPrefix(pair, "GIT") && !strings.HasPrefix(pair, "OTEL_") {
			env = append(env, pair)
		}
	}
	env = append(env, "HOME="+dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1", "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.org")
	run := func(extra []string, ok bool, cmd string, args ...string) string {
		t.Helper()
		c := exec.CommandContext(ctx, cmd, args...)
		c.Env = append(env, extra...)
		c.Dir = dir
		b, err := c.CombinedOutput()
		if (err == nil) != ok || ctx.Err() != nil || bytes.Contains(b, []byte("DATA RACE")) {
			t.Fatalf("%s %v: %v %s", cmd, args, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	for _, name := range []string{"hostkey", "alice", "bob"} {
		run(nil, true, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", name)
	}
	for _, repo := range []string{"one", "two"} {
		run(nil, true, "git", "init", "--bare", "-b", "main", repo+".git")
	}
	path := func(s string) string { _, p, _ := strings.Cut(s, "="); return p }
	config := map[string]any{"https": "127.0.0.1:0", "ssh": "127.0.0.1:0", "host_key": "hostkey", "workers": 2,
		"users":        []any{map[string]any{"name": "alice", "certificate": path(alice[1]), "ssh_key": "alice.pub", "metrics": true}, map[string]any{"name": "bob", "certificate": path(bob[1]), "ssh_key": "bob.pub"}},
		"repositories": []any{map[string]any{"name": "one", "path": filepath.Join(dir, "one.git"), "writers": []string{"alice"}, "readers": []string{"bob"}}, map[string]any{"name": "two", "path": filepath.Join(dir, "two.git"), "writers": []string{"alice", "bob"}}}}
	b, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("host.json", b)
	write("bad.json", bytes.Replace(b, []byte(`"writers":["alice"]`), []byte(`"writers":["nobody"]`), 1))
	run(server, false, bin, "check-config", "bad.json")
	run(server, true, bin, "check-config", "host.json")
	traced := make(chan struct{}, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/traces" && bytes.Contains(data, []byte("gitserver")) && bytes.Contains(data, bytes.Repeat([]byte{0x11}, 16)) {
			select {
			case traced <- struct{}{}:
			default:
			}
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	defer collector.Close()
	proc := exec.CommandContext(ctx, bin, "host", "host.json")
	proc.Dir = dir
	proc.Env = append(append(env, server...), "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT="+collector.URL+"/v1/traces", "OTEL_BSP_SCHEDULE_DELAY=100")
	var logs bytes.Buffer
	proc.Stderr = &logs
	stdout, err := proc.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		proc.Process.Signal(os.Interrupt)
		if err := proc.Wait(); err != nil || strings.Contains(logs.String(), "DATA RACE") {
			t.Errorf("shutdown %v %s", err, logs.String())
		}
	}()
	lines := bufio.NewReader(stdout)
	next := func() string {
		line, err := lines.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(line)
	}
	url := next()
	addr := strings.TrimPrefix(next(), "ssh://")
	key, err := os.ReadFile(filepath.Join(dir, "hostkey.pub"))
	if err != nil {
		t.Fatal(err)
	}
	write("known", []byte("[127.0.0.1]:"+strings.TrimPrefix(addr, "127.0.0.1:")+" "+string(key)))
	client := func(name string, id []string) []string {
		return []string{"GIT_SSL_CAINFO=" + path(id[0]), "GIT_SSL_CERT=" + path(id[1]), "GIT_SSL_KEY=" + path(id[2]), fmt.Sprintf("GIT_SSH_COMMAND=ssh -F /dev/null -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile='%s/known' -i '%s/%s'", dir, dir, name)}
	}
	a, bobEnv := client("alice", alice), client("bob", bob)
	sshURL := func(user, repo string) string { return "ssh://" + user + "@" + addr + "/" + repo + ".git" }
	run(nil, true, "git", "init", "-b", "main", ".")
	write("example", []byte("first\n"))
	run(nil, true, "git", "add", "example")
	run(nil, true, "git", "commit", "-m", "initial")
	run(a, true, "git", "push", sshURL("alice", "one"), "main")
	// Exercise a zero-update flush and new SSH transports. Verify the
	// client exit status as well as every resulting branch on the server.
	run(a, true, "git", "push", sshURL("alice", "one"), "main")
	want := run(nil, true, "git", "rev-parse", "HEAD")
	for i := range 8 {
		ref := fmt.Sprintf("refs/heads/session-%d", i)
		output := run(a, true, "git", "push", sshURL("alice", "one"), "HEAD:"+ref)
		if strings.Contains(output, "Broken pipe") || run(nil, true, "git", "-C", "one.git", "rev-parse", ref) != want {
			t.Fatalf("incomplete SSH push: %s", output)
		}
	}
	run(bobEnv, true, "git", "clone", url+"/one.git", "copy")
	run(bobEnv, false, "git", "push", url+"/one.git", "HEAD:topic")
	run(bobEnv, false, "git", "push", sshURL("bob", "one"), "HEAD:topic")
	run(bobEnv, true, "git", "push", url+"/two.git", "main")
	run(a, true, "git", "commit", "--allow-empty", "-m", "next")
	run(a, true, "git", "push", url+"/two.git", "main")
	run(bobEnv, true, "git", "clone", sshURL("bob", "two"), "over-ssh")
	run(bobEnv, true, "git", "-C", "copy", "fetch", sshURL("bob", "two"), "main")
	if run(nil, true, "git", "rev-parse", "HEAD") != run(nil, true, "git", "-C", "copy", "rev-parse", "FETCH_HEAD") {
		t.Fatal("lost fetch")
	}
	run(a, false, "git", "push", sshURL("alice", "one"), "HEAD:refs/tags/tag")
	run(a, false, "git", "push", sshURL("alice", "one"), ":main")
	run(a, false, "git", "push", "--force", sshURL("alice", "two"), "HEAD^:main")
	run(a, false, "git", "ls-remote", url+"/missing.git")
	// Concurrent independent writers race to create the same branch.
	// Their commits are siblings, so exactly one can succeed.
	const clients = 12
	results := make(chan string, clients)
	start := make(chan struct{})
	for i := range clients {
		id := run(nil, true, "git", "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", fmt.Sprint(i))
		go func() {
			<-start
			cmd := exec.CommandContext(ctx, "git", "push", url+"/two.git", id+":refs/heads/contest")
			cmd.Dir = dir
			cmd.Env = append(append([]string{}, env...), a...)
			if cmd.Run() != nil {
				results <- ""
				return
			}
			results <- id
		}()
	}
	close(start)
	var winners []string
	for range clients {
		if id := <-results; id != "" {
			winners = append(winners, id)
		}
	}
	if len(winners) != 1 || run(nil, true, "git", "-C", "two.git", "rev-parse", "contest") != winners[0] {
		t.Fatalf("expected one published winner, got %v", winners)
	}
	for _, repo := range []string{"one.git", "two.git"} {
		run(nil, true, "git", "-C", repo, "fsck", "--strict")
	}
	get := func(identity []string, route string, status int) string {
		t.Helper()
		cert, err := tls.LoadX509KeyPair(path(identity[1]), path(identity[2]))
		if err != nil {
			t.Fatal(err)
		}
		httpClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{cert}}}}
		defer httpClient.CloseIdleConnections()
		req, _ := http.NewRequest("GET", url+route, nil)
		req.Header.Set("traceparent", "00-"+strings.Repeat("11", 16)+"-0123456789abcdef-01")
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s %s", route, resp.Status)
		}
		data, _ := io.ReadAll(resp.Body)
		return string(data)
	}
	get(bob, "/metrics", 403)
	get(alice, "/healthz", 200)
	get(alice, "/readyz", 200)
	old := filepath.Join(dir, "two.git")
	if err := os.Rename(old, old+".moved"); err != nil {
		t.Fatal(err)
	}
	get(alice, "/readyz", 503)
	if err := os.Rename(old+".moved", old); err != nil {
		t.Fatal(err)
	}
	get(alice, "/readyz", 200)
	get(alice, "/one.git/info/refs?service=git-upload-pack", 200)
	metrics := get(alice, "/metrics", 200)
	for _, want := range []string{"gitserver_workers 2", `transport="ssh"`, `transport="https"`, "gitserver_request_duration_seconds_bucket"} {
		if !strings.Contains(metrics, want) {
			t.Fatal(metrics)
		}
	}
	select {
	case <-traced:
	case <-time.After(10 * time.Second):
		t.Fatal("missing propagated trace")
	}
}
