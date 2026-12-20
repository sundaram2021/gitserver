package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Test-only CA, distinct client and server keys, short validity and loopback
// SAN. No credential leaves the temporary directory.
func identities(t *testing.T) (server, client, reader []string, roots *x509.CertPool) {
	t.Helper()
	dir := t.TempDir()
	save := func(name, kind string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	caPub, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, caPub, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caPath := save("ca.pem", "CERTIFICATE", der)
	ca, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots = x509.NewCertPool()
	roots.AddCert(ca)
	var serial int64 = 10
	issue := func(name string, usage x509.ExtKeyUsage) []string {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		serial++
		cert := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
		der, err := x509.CreateCertificate(rand.Reader, cert, ca, pub, caKey)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return []string{"GITSERVER_CA=" + caPath, "GITSERVER_CERT=" + save(name+".pem", "CERTIFICATE", der), "GITSERVER_KEY=" + save(name+".key", "PRIVATE KEY", keyDER)}
	}
	return issue("server", x509.ExtKeyUsageServerAuth), issue("client", x509.ExtKeyUsageClientAuth), issue("reader", x509.ExtKeyUsageClientAuth), roots
}

var raceCLI bool

func buildCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mygitserver.exe")
	build := []string{"build"}
	if raceCLI {
		build = append(build, "-race")
		t.Setenv("GORACE", "halt_on_error=1 atexit_sleep_ms=0")
	}
	build = append(build, "-o", bin, ".")
	if out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), build...).CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return bin
}

func TestHTTPSExchange(t *testing.T) {
	bin := buildCLI(t)
	server, client, reader, roots := identities(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	runAs := func(identity []string, dir string, success bool, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), identity...)
		out, err := cmd.CombinedOutput()
		if (err == nil) != success {
			t.Fatalf("%v: %s (%v)", args, out, err)
		}
		return string(out)
	}
	run := func(dir string, success bool, args ...string) string {
		t.Helper()
		return runAs(client, dir, success, args...)
	}
	for _, dir := range []string{a, b, c} {
		run(dir, true, "init")
	}
	serve := exec.CommandContext(ctx, bin, "serve", "127.0.0.1:0")
	serve.Dir = b
	serve.Env = append(append(os.Environ(), server...), "GITSERVER_WRITER_CERT="+strings.TrimPrefix(client[1], "GITSERVER_CERT="))
	stdout, err := serve.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	serve.Stderr = os.Stderr
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); serve.Wait() }()
	url, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	url = strings.TrimSpace(url)
	if !strings.HasPrefix(url, "https://127.0.0.1:") {
		t.Fatalf("unexpected address %s", url)
	}
	unauth := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}}}
	defer unauth.CloseIdleConnections()
	if resp, err := unauth.Post(url+"/v1/pull", "application/json", bytes.NewReader([]byte(`{"branch":"main"}`))); err == nil {
		resp.Body.Close()
		t.Fatal("client without a certificate completed an HTTPS request")
	}
	save := func(dir, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "a"), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		run(dir, true, "add", "a")
		run(dir, true, "commit", "-m", data)
	}
	save(a, "one")
	run(a, false, "push", strings.Replace(url, "https:", "http:", 1))
	runAs(reader, a, false, "push", url)
	run(a, true, "push", url)
	runAs(reader, c, true, "pull", "--worktree", url)
	if data, err := os.ReadFile(filepath.Join(c, "a")); err != nil || string(data) != "one" {
		t.Fatal("initial worktree pull failed", err)
	}
	save(c, "two")
	run(c, true, "push", url)
	save(a, "conflicting")
	run(a, false, "push", url)
	run(a, false, "pull", url)
	run(a, true, "resolve", "--theirs", "a")
	run(a, true, "merge", "--worktree", "--continue")
	if data, err := os.ReadFile(filepath.Join(a, "a")); err != nil || string(data) != "two" {
		t.Fatal("merge did not update worktree", err)
	}
	run(a, true, "push", url)
	if strings.Count(run(b, true, "log"), "commit ") != 4 {
		t.Fatal("remote lost a parent")
	}
	run(a, true, "rm", "a")
	run(a, true, "commit", "-m", "remove")
	runAs(reader, a, false, "push", url)
	run(a, true, "push", url)
	runAs(reader, c, true, "pull", "--worktree", url)
	if _, err := os.Stat(filepath.Join(c, "a")); !os.IsNotExist(err) {
		t.Fatal("clean tracked deletion was not applied")
	}
	if _, err := os.Stat(filepath.Join(a, "a")); err != nil {
		t.Fatal("staged removal should preserve the working file")
	}
}
