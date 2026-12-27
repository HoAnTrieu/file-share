package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"transfer/internal/control"
	"transfer/internal/lanhttps"
	"transfer/internal/portcfg"
	"transfer/internal/status"
)

func httpsPort(dir, url string) int {
	if addr, err := lanhttps.Parse(url); err == nil && addr.IsValid() {
		return int(addr.Port())
	}
	if p, ok := portcfg.Load(filepath.Join(dir, "lan-https.port")); ok {
		return p
	}
	return 18443
}

func saveHTTPSPort(dir string, port int) error {
	return portcfg.Save(filepath.Join(dir, "lan-https.port"), port)
}

// Windows can allow a specific address to shadow an existing wildcard
// listener. Only probe an address assigned to this PC.
func startWindowsLAN(dir, url string, handler http.Handler) (*lanhttps.Listener, error) {
	addr, err := lanhttps.Parse(url)
	if err != nil || !addr.IsValid() {
		return nil, err
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		ip, ok := a.(*net.IPNet)
		if !ok || !ip.IP.Equal(net.IP(addr.Addr().AsSlice())) {
			continue
		}
		conn, err := net.DialTimeout("tcp4", addr.String(), 400*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil, errors.New("HTTPS port in use")
		}
		return lanhttps.Start(dir, url, handler)
	}
	return nil, errors.New("LAN address unavailable")
}

// Call with lanMu held. Bind replacement HTTPS first; ChangePort also
// pre-binds HTTP, so a conflict leaves both original listeners in place.
func applyPorts(ctl *control.Controller, tr *status.Tracker, dir string, handler http.Handler, old *lanhttps.Listener, h, s int) (*lanhttps.Listener, error) {
	if portcfg.Validate(h) != nil || portcfg.Validate(s) != nil {
		return old, errors.New("Use ports 1024-65535")
	}
	if h == s {
		return old, errors.New("HTTP and HTTPS need different ports")
	}
	if snap := tr.Snapshot(); snap.UploadActive+snap.DownloadActive > 0 {
		return old, errors.New("Finish transfers before changing ports")
	}
	next := old
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if old != nil && old.Port() != s {
		addr, err := lanhttps.Parse(old.URL())
		if err != nil {
			return old, err
		}
		url := "https://" + net.JoinHostPort(addr.Addr().String(), strconv.Itoa(s))
		next, err = startWindowsLAN(dir, url, handler)
		if err != nil {
			return old, errors.New("HTTPS unavailable; check port and CA")
		}
	}
	if h != ctl.Port() || !ctl.Running() {
		if err := ctl.ChangePort(h); err != nil {
			if next != old {
				_ = next.Shutdown(ctx)
			}
			return old, errors.New("HTTP port unavailable")
		}
	}
	if next != old {
		if err := old.Shutdown(ctx); err != nil {
			tr.Log("Previous HTTPS shutdown timed out")
		}
	}
	return next, nil
}

func savedLAN(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "lan-https.url"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func saveLAN(dir, url string) error {
	if _, err := lanhttps.Parse(url); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".https-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(url)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "lan-https.url"))
}

// Re-encode only the public certificate. Never open the key directory in Explorer.
func exportCA(dir, out string) error {
	b, err := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
	if err != nil {
		return err
	}
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return errors.New("invalid public CA")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.IsCA || cert.CheckSignatureFrom(cert) != nil {
		return errors.New("invalid public CA")
	}
	return os.WriteFile(filepath.Join(out, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0644)
}

func revealCA(dir string) error {
	out, err := os.MkdirTemp("", "TRANSFER-Public-CA-")
	if err != nil {
		return err
	}
	if err := exportCA(dir, out); err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"), out)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
