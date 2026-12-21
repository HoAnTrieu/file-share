package lanhttps

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

const origin = "https://192.168.1.61:18443"

func TestLANConfig(t *testing.T) {
	if addr, err := Parse(""); err != nil || addr.IsValid() {
		t.Fatal("default must be disabled")
	}
	for _, raw := range []string{"http://192.168.1.61:18443", "https://localhost:18443",
		"https://127.0.0.1:18443", "https://203.0.113.4:18443", "https://0.0.0.0:18443",
		"https://10.0.0.1:0", "https://10.0.0.1:443", "https://10.0.0.1:99999",
		"https://user@10.0.0.1:18443", origin + "/path", origin + "?x", origin + "#secret"} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	addr, err := Parse(origin)
	if err != nil || addr.String() != "192.168.1.61:18443" {
		t.Fatalf("parse: %v %v", addr, err)
	}
	h := Wrap(addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" {
			t.Error("trusted proxy headers on direct LAN listener")
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		peer, host, from string
		want             int
	}{
		{"192.168.1.9:1234", addr.String(), origin, 204},
		{"172.19.0.1:8888", addr.String(), "", 204},
		{"203.0.113.4:1234", addr.String(), origin, 403},
		{"10.0.0.8:1234", "other.example", origin, 403},
		{"10.0.0.8:1234", addr.String(), "https://other.example", 403},
	} {
		req := httptest.NewRequest("POST", origin+"/api/uploads", nil)
		req.RemoteAddr, req.Host = tc.peer, tc.host
		req.Header.Set("X-Forwarded-For", "10.0.0.1")
		req.Header.Set("X-Real-IP", "10.0.0.1")
		if tc.from != "" {
			req.Header.Set("Origin", tc.from)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestPersistentCA(t *testing.T) {
	synctest.Test(t, testPersistentCA)
}

func testPersistentCA(t *testing.T) {
	dir := t.TempDir()
	roots := x509.NewCertPool()
	for i, raw := range []string{origin, origin, "https://10.0.0.42:18443"} {
		addr, _ := Parse(raw)
		cfg, err := TLSConfig(dir, addr.Addr())
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			pem, err := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
			if err != nil || !roots.AppendCertsFromPEM(pem) {
				t.Fatalf("CA: %v", err)
			}
		}
		if cfg.MinVersion < tls.VersionTLS12 {
			t.Fatal("TLS minimum")
		}
		for _, advance := range []time.Duration{0, 370 * 24 * time.Hour} {
			time.Sleep(advance) // virtual clock; exercise renewal between handshakes
			cert, err := cfg.GetCertificate(&tls.ClientHelloInfo{})
			if err != nil {
				t.Fatal(err)
			}
			leaf, err := x509.ParseCertificate(cert.Certificate[0])
			if err != nil || leaf.IsCA || len(leaf.IPAddresses) != 1 || len(leaf.DNSNames) > 0 {
				t.Fatalf("invalid leaf: %v", err)
			}
			if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: addr.Addr().String()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	key := filepath.Join(dir, "lan-tls", "ca.key")
	if runtime.GOOS != "windows" {
		for _, path := range []string{filepath.Dir(key), key} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("unsafe permissions: %v", err)
			}
		}
	}
	if err := os.WriteFile(key, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	addr, _ := Parse(origin)
	if _, err := TLSConfig(dir, addr.Addr()); err == nil {
		t.Fatal("silently replaced damaged CA")
	}
}

func TestUnsafeCAStorage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	addr, _ := Parse(origin)
	dir := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "lan-tls")); err != nil {
		t.Fatal(err)
	}
	if _, err := TLSConfig(dir, addr.Addr()); err == nil {
		t.Fatal("accepted symlink directory")
	}
	dir = t.TempDir()
	if _, err := TLSConfig(dir, addr.Addr()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "lan-tls", "ca.key"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := TLSConfig(dir, addr.Addr()); err == nil {
		t.Fatal("accepted exposed CA key")
	}
}
