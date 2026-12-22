package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// says runs a command, and checks how it ends and what it says.
func says(t *testing.T, code int, want string, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if got := run(t.Context(), args, &out, &out); got != code || !strings.Contains(out.String(), want) {
		t.Errorf("%v: exit code %d, want %d and %q in:\n%s", args, got, code, want, &out)
	}
}

func TestBackupCommands(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	folder, data, other := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "new")
	file := filepath.Join(t.TempDir(), "omgmedia-backup.tar.gz")
	config := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(config, []byte("[web]\nlisten = \":8081\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	says(t, 0, "Tunes", "-data-dir", data, "library", "add", "-kind", "music", "-dlna", "no", "-name", "Tunes", folder)

	says(t, 2, "Usage", "-data-dir", data, "backup")
	says(t, 2, "Usage", "-data-dir", data, "restore", "-help")
	says(t, 1, "make a backup", "-data-dir", filepath.Join(folder, "nothing"), "backup", file)
	says(t, 0, "Backed up", "-config", config, "-data-dir", data, "backup", file)
	says(t, 1, "exists", "-data-dir", data, "backup", file)

	says(t, 1, "restore a backup", "-data-dir", data, "restore", file) // there's data
	says(t, 0, "config.toml", "-data-dir", other, "restore", file)
	says(t, 0, "Tunes", "-data-dir", other, "library", "list")
}

func TestHealth(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	status := http.StatusOK
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("asked for %s", r.URL)
		}
		w.WriteHeader(status)
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	at := server.Listener.Addr().String()
	says(t, 0, "", "-web-listen", at, "health")
	says(t, 0, "", "-web-listen", strings.Replace(at, "127.0.0.1", "", 1), "health")
	status = http.StatusInternalServerError
	says(t, 1, "isn't well", "-web-listen", at, "health")
	server.Close()
	says(t, 1, "doesn't answer", "-web-listen", at, "health")
	status = http.StatusOK

	// With a certificate that's out of date, made by itself, for another name.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"media.example"}, NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour)}
	cert, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(t.TempDir(), "cert.pem"), filepath.Join(t.TempDir(), "key.pem")
	for name, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: cert}, keyFile: {Type: "PRIVATE KEY", Bytes: private}} {
		if err := os.WriteFile(name, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	secure := httptest.NewUnstartedServer(handler)
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	secure.StartTLS()
	defer secure.Close()
	says(t, 0, "", "-web-listen", secure.Listener.Addr().String(), "-web-tls-cert", certFile, "-web-tls-key", keyFile, "health")
	// Someone else on that port isn't us.
	stranger := httptest.NewUnstartedServer(handler)
	stranger.Config.ErrorLog = nil
	stranger.StartTLS()
	defer stranger.Close()
	says(t, 1, "doesn't answer", "-web-listen", stranger.Listener.Addr().String(), "-web-tls-cert", certFile, "-web-tls-key", keyFile, "health")
}
