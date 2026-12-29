// Command baseline runs stock git-http-backend behind a loopback-only mTLS
// CGI listener. It is for the disposable benchmark fixture only.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"path/filepath"
	"time"
)

func main() {
	certs := x509.NewCertPool()
	pem, err := os.ReadFile("ca.pem")
	if err != nil || !certs.AppendCertsFromPEM(pem) {
		log.Fatal("missing fixture CA")
	}
	dir, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	handler := &cgi.Handler{Path: filepath.Join(os.Args[2], "git-http-backend"), Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + filepath.Join(dir, "baseline"), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=bench"}}
	s := &http.Server{Addr: "127.0.0.1:" + os.Args[1], Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Minute, TLSConfig: &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: certs, MinVersion: tls.VersionTLS13}}
	log.Fatal(s.ListenAndServeTLS("server.pem", "server.key"))
}
