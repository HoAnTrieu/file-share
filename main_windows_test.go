//go:build windows

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"transfer/internal/control"
	"transfer/internal/lanhttps"
	"transfer/internal/status"
)

func TestApplyPorts(t *testing.T) {
	dir := t.TempDir()
	tr := status.New()
	ctl := control.New("127.0.0.1:0", nil, tr, nil)
	if err := ctl.Start(); err != nil {
		t.Fatal(err)
	}
	defer ctl.Stop()
	h := ctl.Port()
	old, err := lanhttps.Start(dir, "https://"+testWindowsLANAddr(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Shutdown(context.Background())
	ca, _ := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("missing LAN CA")
	}
	checkTLS := func(l *lanhttps.Listener) {
		t.Helper()
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", strings.TrimPrefix(l.URL(), "https://"), &tls.Config{RootCAs: roots})
		if err != nil {
			t.Fatal("lost trusted HTTPS", err)
		}
		conn.Close()
	}
	busy, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	b := busy.Addr().(*net.TCPAddr).Port
	free := func() int { return int(netip.MustParseAddrPort(testWindowsLANAddr(t)).Port()) }
	nh, ns := free(), free()
	for _, pair := range [][2]int{{nh, b}, {b, ns}, {nh, nh}, {80, ns}, {nh, 65536}, {nh, ns}} {
		if pair == [2]int{nh, ns} {
			tr.SetQueue(1, 0, 0, 0)
		}
		if _, err := applyPorts(ctl, tr, dir, nil, old, pair[0], pair[1]); err == nil {
			t.Fatal("accepted", pair)
		}
		if ctl.Port() != h || !ctl.Running() {
			t.Fatal("lost HTTP")
		}
		checkTLS(old)
	}
	tr.SetQueue(0, 0, 0, 0)
	next, err := applyPorts(ctl, tr, dir, nil, old, nh, ns)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Shutdown(context.Background())
	checkTLS(next)
	after, _ := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
	if next.Port() != ns || ctl.Port() != nh || len(ca) == 0 || string(after) != string(ca) {
		t.Fatal("port/CA mismatch")
	}
	if err := saveHTTPSPort(dir, ns); err != nil || httpsPort(dir, "") != ns || savedLAN(dir) != "" {
		t.Fatal("disabled preference", err)
	}
	if httpsPort(dir, old.URL()) != old.Port() {
		t.Fatal("URL override ignored")
	}
}

func TestURLsForPortWithLANKeepsHTTPAndAddsOnlyStartedHTTPS(t *testing.T) {
	wantHTTP := urlsForPort("", 18080)
	got := urlsForPortWithLAN("", 18080, nil)
	if !reflect.DeepEqual(got, wantHTTP) || got[0] != "http://localhost:18080" {
		t.Fatalf("disabled URLs = %#v, want HTTP URLs %#v", got, wantHTTP)
	}
	ip, err := netip.ParseAddr(localIP())
	if err != nil || !ip.IsValid() || !ip.IsPrivate() {
		t.Skip("no private LAN IPv4 available")
	}
	probe, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(probe.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	addr, err := netip.ParseAddrPort(net.JoinHostPort(ip.String(), port))
	if err != nil {
		t.Fatal(err)
	}
	lan, err := lanhttps.Start(t.TempDir(), "https://"+addr.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = lan.Shutdown(ctx)
	})
	got = urlsForPortWithLAN("", 18080, lan)
	wantTLS := "https://" + addr.String()
	if len(got) != len(wantHTTP)+1 || got[0] != wantTLS {
		t.Fatalf("URLs = %#v", got)
	}
}

func TestLANPreferenceAndExport(t *testing.T) {
	dir := t.TempDir()
	if savedLAN(dir) != "" {
		t.Fatal("LAN must be opt-in")
	}
	url := "https://" + testWindowsLANAddr(t)
	if err := saveLAN(dir, url); err != nil || savedLAN(dir) != url {
		t.Fatal("preference", err)
	}
	if err := saveLAN(dir, "https://8.8.8.8:18443"); err == nil {
		t.Fatal("accepted public address")
	}
	if err := saveLAN(dir, ""); err != nil || savedLAN(dir) != "" {
		t.Fatal("disable", err)
	}
	ip := netip.MustParseAddrPort(strings.TrimPrefix(url, "https://")).Addr()
	if _, err := lanhttps.TLSConfig(dir, ip); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := exportCA(dir, out); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(out)
	if err != nil || len(files) != 1 || files[0].Name() != "ca.crt" {
		t.Fatal(files, err)
	}
	want, _ := os.ReadFile(filepath.Join(dir, "lan-tls", "ca.crt"))
	got, err := os.ReadFile(filepath.Join(out, "ca.crt"))
	if err != nil || string(want) != string(got) {
		t.Fatal("CA mismatch")
	}
}

func TestLANStatusShowsExportInstructionOnlyWhenListenerStarts(t *testing.T) {
	tracker := status.New()
	recordLANFailure(tracker, true)
	snap := tracker.Snapshot()
	if snap.ServerError != "LAN HTTPS unavailable" || len(snap.URLs) != 0 {
		t.Fatalf("failed listener status = %+v", snap)
	}
	for _, line := range snap.LogLines {
		if strings.Contains(line, "C:\\") || strings.Contains(line, "ca.key") {
			t.Fatalf("unsafe failure detail logged: %q", line)
		}
	}
	lan, err := lanhttps.Start(t.TempDir(), "https://"+testWindowsLANAddr(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = lan.Shutdown(ctx)
	})
	if snap = tracker.Snapshot(); snap.ServerError != "LAN HTTPS unavailable" {
		t.Fatal("listener startup should not silently alter GUI state")
	}
	recordLANReady(tracker, true, lan)
	tracker.SetURLs(urlsForPortWithLAN("", 18080, lan))
	snap = tracker.Snapshot()
	if snap.ServerError != "" || !slices.Contains(snap.URLs, lan.URL()) || !strings.Contains(strings.Join(snap.LogLines, "\n"), "ca.crt") {
		t.Fatalf("ready LAN HTTPS status = %+v", snap)
	}
}

func testWindowsLANAddr(t *testing.T) string {
	t.Helper()
	ip, err := netip.ParseAddr(localIP())
	if err != nil || !ip.IsValid() || !ip.IsPrivate() {
		t.Skip("no private LAN IPv4 available")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}
