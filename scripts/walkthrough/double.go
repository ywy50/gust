package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// double stands in for GitHub. The real curl reaches it through a proxy
// setting, so the documented URLs, redirects and certificate checks all run.
type double struct {
	tag, revision, assets, root string

	mu      sync.Mutex
	refused []string
	served  []string
}

var hosts = []string{"github.com", "api.github.com", "raw.githubusercontent.com"}

const repository = "/repositories/1518197283/"

func (d *double) note(list *[]string, entry string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	*list = append(*list, entry)
}

func (d *double) release(w http.ResponseWriter, r *http.Request) {
	d.note(&d.served, r.Host+r.URL.Path)
	files, err := os.ReadDir(d.assets)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	download := "github.com/ywy50/gust/releases/download/" + d.tag + "/"
	switch path := r.Host + r.URL.Path; {
	case path == "raw.githubusercontent.com/ywy50/gust/main/scripts/release-install.sh":
		http.ServeFile(w, r, filepath.Join(d.root, "scripts/release-install.sh"))
	case path == "github.com/ywy50/gust/releases/latest":
		http.Redirect(w, r, "/ywy50/gust/releases/tag/"+d.tag, http.StatusFound)
	case path == "github.com/ywy50/gust/releases/tag/"+d.tag:
	case strings.HasPrefix(path, download):
		http.ServeFileFS(w, r, os.DirFS(d.assets), strings.TrimPrefix(path, download))
	case path == "api.github.com"+repository+"releases/latest", path == "api.github.com"+repository+"releases/tags/"+d.tag:
		list := []map[string]any{}
		for i, f := range files {
			data, err := os.ReadFile(filepath.Join(d.assets, f.Name()))
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			list = append(list, map[string]any{"id": i + 1, "name": f.Name(), "size": len(data), "state": "uploaded",
				"digest": fmt.Sprintf("sha256:%x", sha256.Sum256(data))})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": d.tag, "draft": false, "prerelease": false, "assets": list})
	case path == "api.github.com"+repository+"commits/"+d.tag:
		fmt.Fprint(w, d.revision)
	default:
		http.NotFound(w, r)
	}
}

// start returns the proxy URL and the certificate that curl has to trust.
func (d *double) start(dir string) (proxy, ca string, stop func(), err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", nil, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Gust release double"},
		DNSNames: hosts, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return "", "", nil, err
	}
	ca = filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		return "", "", nil, err
	}
	github := httptest.NewUnstartedServer(http.HandlerFunc(d.release))
	github.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	github.StartTLS()
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, _ := net.SplitHostPort(r.Host)
		if r.Method != http.MethodConnect || port != "443" || !slices.Contains(hosts, host) {
			d.note(&d.refused, r.Method+" "+r.Host)
			http.Error(w, "the release double refuses this host", http.StatusForbidden)
			return
		}
		up, err := net.Dial("tcp", github.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer up.Close()
		down, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer down.Close()
		fmt.Fprint(down, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { _, _ = io.Copy(up, down); up.Close() }()
		_, _ = io.Copy(down, up)
	}))
	return gate.URL, ca, func() { gate.Close(); github.CloseClientConnections(); github.Close() }, nil
}
