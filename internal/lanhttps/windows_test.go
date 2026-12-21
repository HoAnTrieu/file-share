package lanhttps

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWindowsListenerDisabledDoesNotCreateCA(t *testing.T) {
	dir := t.TempDir()
	l, err := Start(dir, "", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if err != nil || l != nil {
		t.Fatalf("disabled listener = %#v, err=%v", l, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lan-tls")); !os.IsNotExist(err) {
		t.Fatalf("disabled mode created CA directory: %v", err)
	}
}

func TestWindowsListenerServesAndShutsDown(t *testing.T) {
	addr := testPrivateAddr(t)
	dir := t.TempDir()
	l, err := Start(dir, "https://"+addr.String(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = l.Shutdown(ctx)
	})
	ca := mustPool(t, filepath.Join(dir, "lan-tls", "ca.crt"))
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: ca, MinVersion: tls.VersionTLS12},
	}, Timeout: 3 * time.Second}
	res, err := client.Get("https://" + addr.String() + "/api/healthz")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || l.URL() != "https://"+addr.String() {
		t.Fatalf("status=%d url=%q", res.StatusCode, l.URL())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := l.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get("https://" + addr.String() + "/api/healthz"); err == nil {
		t.Fatal("request succeeded after shutdown")
	}
}

func TestWindowsListenerRejectsBadOrOccupiedURL(t *testing.T) {
	dir := t.TempDir()
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if l, err := Start(dir, "http://192.168.1.43:18443", h); err == nil || l != nil {
		t.Fatalf("invalid URL accepted: listener=%v err=%v", l, err)
	}
	addr := testPrivateAddr(t)
	occupied, err := net.Listen("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	if l, err := Start(dir, "https://"+addr.String(), h); err == nil || l != nil {
		t.Fatalf("occupied port accepted: listener=%v err=%v", l, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lan-tls")); !os.IsNotExist(err) {
		t.Fatalf("failed start left CA directory: %v", err)
	}
}

func TestWindowsListenerAdvertisesOnlyStartedLANURL(t *testing.T) {
	addr := testPrivateAddr(t)
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	started, err := Start(t.TempDir(), "https://"+addr.String(), h)
	if err != nil {
		t.Fatal(err)
	}
	defer started.Shutdown(context.Background())
	if got := started.URL(); got != "https://"+addr.String() {
		t.Fatalf("started URL = %q", got)
	}
	var disabled *Listener
	if got := disabled.URL(); got != "" {
		t.Fatalf("disabled URL = %q", got)
	}
}

func TestWindowsListenerStartErrorDoesNotAdvertiseOrigin(t *testing.T) {
	dir := t.TempDir()
	addr := testPrivateAddr(t)
	occupied, err := net.Listen("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	listener, startErr := Start(dir, "https://"+addr.String(), http.NotFoundHandler())
	if startErr == nil || listener != nil {
		t.Fatalf("occupied listener=%v err=%v", listener, startErr)
	}
	if listener != nil && listener.URL() != "" {
		t.Fatalf("failed start advertised %q", listener.URL())
	}
}

func TestOriginsWithListenerKeepsHTTPAndAddsOnlyStartedHTTPS(t *testing.T) {
	httpURLs := []string{"http://192.168.1.43:18080", "http://localhost:18080"}
	if got := OriginsWithListener(httpURLs, nil); !reflect.DeepEqual(got, httpURLs) {
		t.Fatalf("disabled origins = %#v", got)
	}
	ip := testPrivateIP(t)
	addr := net.JoinHostPort(ip.String(), "18443")
	listener, err := Start(t.TempDir(), "https://"+addr, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = listener.Shutdown(ctx)
	})
	want := append(append([]string(nil), httpURLs...), "https://"+addr)
	if got := OriginsWithListener(httpURLs, listener); !reflect.DeepEqual(got, want) {
		t.Fatalf("origins = %#v, want %#v", got, want)
	}
}

func testPrivateAddr(t *testing.T) netip.AddrPort {
	t.Helper()
	ip := testPrivateIP(t)
	port := freeTestPortFor(t, ip)
	return netip.AddrPortFrom(ip, port)
}

func testPrivateIP(t *testing.T) netip.Addr {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var ip netip.Addr
			switch v := raw.(type) {
			case *net.IPNet:
				if v.IP.To4() != nil {
					ip, _ = netip.ParseAddr(v.IP.To4().String())
				}
			case *net.IPAddr:
				if v.IP.To4() != nil {
					ip, _ = netip.ParseAddr(v.IP.To4().String())
				}
			}
			if ip.IsValid() && ip.IsPrivate() {
				return ip
			}
		}
	}
	t.Skip("no private IPv4 interface available")
	return netip.Addr{}
}

func freeTestPortFor(t *testing.T, ip netip.Addr) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", netip.AddrPortFrom(ip, 0).String())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	var n uint64
	if _, err := fmt.Sscan(port, &n); err != nil || n < 1024 || n > 65535 {
		t.Fatalf("bad test port %q", port)
	}
	return uint16(n)
}

func mustPool(t *testing.T, path string) *x509.CertPool {
	t.Helper()
	pem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("invalid CA PEM")
	}
	return pool
}
