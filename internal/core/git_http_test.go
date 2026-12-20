package core

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitCommandPreflight(t *testing.T) {
	g := gitRepo{idWidth: 40}
	id := strings.Repeat("a", 40)
	old := strings.Repeat("0", 40)
	packet := func(a, b, ref string) string {
		text := a + " " + b + " " + ref
		return fmt.Sprintf("%04x%s", len(text)+4, text)
	}
	valid := packet(old, id, "refs/heads/main\x00 report-status atomic")
	for _, v := range []string{valid + "0000PACK", "0000", valid + packet(old, id, "refs/heads/feature/demo") + "0000"} {
		if !g.branchUpdates(strings.NewReader(v)) {
			t.Errorf("rejected valid request %q", v)
		}
	}
	for _, v := range []string{"", "001e", "ffff", "0000PACK", valid, valid + valid + "0000",
		packet(id, old, "refs/heads/main") + "0000", packet("bad", id, "refs/heads/main") + "0000",
		valid + packet(old, id, "refs/heads/main") + "0000", valid + packet(old, id, "refs/tags/x") + "0000"} {
		if g.branchUpdates(strings.NewReader(v)) {
			t.Errorf("accepted invalid request %q", v)
		}
	}
}

func TestGitRequestLimits(t *testing.T) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	_, err := z.Write(make([]byte, 4096))
	must(t, err)
	must(t, z.Close())
	for _, test := range []struct {
		body, encoding string
		chunked        bool
		want           int
	}{
		{"", "", false, 400}, {"0000", "br", false, 415}, {"invalid", "gzip", false, 400},
		{strings.Repeat("x", 129), "", false, 413}, {strings.Repeat("x", 129), "", true, 413},
		{compressed.String(), "gzip", true, 413}, {strings.Repeat("x", 128), "", false, 0},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
		if test.chunked {
			r.ContentLength = -1
		}
		r.Header.Set("Content-Encoding", test.encoding)
		f, status := readGitRequest(httptest.NewRecorder(), r, 128)
		if f != nil {
			removeGitRequest(f)
		}
		if status != test.want {
			t.Errorf("encoding %q, chunked %v: got %d, want %d", test.encoding, test.chunked, status, test.want)
		}
	}
}

func TestGitHTTPAuthorizationAndRoutes(t *testing.T) {
	leaf := &x509.Certificate{Raw: []byte("reader")}
	h := &gitHTTP{writer: &x509.Certificate{Raw: []byte("writer")}}
	for _, test := range []struct {
		method, path string
		trusted      bool
		status       int
	}{
		{"GET", "/repo.git/info/refs?service=git-upload-pack", false, 401},
		{"GET", "/repo.git/info/refs?service=git-receive-pack", true, 403},
		{"POST", "/repo.git/git-receive-pack", true, 403},
		{"GET", "/repo.git/info/refs?service=git-upload-pack&other=1", true, 404},
		{"GET", "/repo.git/%69nfo/refs?service=git-upload-pack", true, 404},
		{"GET", "/repo.git/HEAD", true, 404},
		{"POST", "/repo.git/../git-upload-pack", true, 404},
		{"GET", "/repo.git/info/refs?service=git-upload-pack", true, 503},
	} {
		r := httptest.NewRequest(test.method, test.path, nil)
		if test.trusted {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}, VerifiedChains: [][]*x509.Certificate{{leaf}}}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Errorf("%s %s: got %d, want %d", test.method, test.path, w.Code, test.status)
		}
	}
}
