//go:build !windows

package dashboard

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
	"transfer/internal/status"
)

func TestRenderEncryptedDashboard(t *testing.T) {
	snap := status.Snapshot{
		CompressionMode: "force",
		Stored: status.CompressionStats{
			GzipParts: 1, OriginalBytes: 10, StoredBytes: 30,
		},
	}
	got := Render(snap, false)
	for _, want := range []string{"e2ee-v1", "policy=force", "compression ratio shown on sender only"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	// The server only sees ciphertext: it must not claim compression savings,
	// original bytes, or raw/gzip part counts that it cannot observe.
	for _, bad := range []string{"saved=", "raw=", "gzip=", "original=", "stored=", "NaN"} {
		if strings.Contains(got, bad) {
			t.Fatalf("dashboard contains unobservable metric %q:\n%s", bad, got)
		}
	}
}

func TestSnapshotAndSocketCleanup(t *testing.T) {
	dir := t.TempDir()
	tracker := status.New()
	tracker.SetServer(true, nil)
	tracker.SetQueue(1, 2, 0, 3)
	tracker.SetUpload("hello.txt", .5, "")
	closeSocket, err := Serve(dir, tracker)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Serve(dir, tracker); err == nil {
		t.Fatal("second server replaced live socket")
	}
	s, err := Fetch(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if !s.ServerRunning || s.UploadActive != 1 || s.DownloadWaiting != 3 || s.UploadName != "hello.txt" {
		t.Fatalf("snapshot = %+v", s)
	}
	if s.Goroutines < 1 || s.HeapBytes == 0 || !strings.Contains(Render(s, false), "SQLite/WAL") {
		t.Fatal("missing runtime diagnostics")
	}
	if info, err := os.Stat(SocketPath(dir)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("socket permissions: %v %v", info, err)
	}
	closeSocket()
	if _, err := os.Lstat(SocketPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
	if _, err := Fetch(context.Background(), dir); err == nil {
		t.Fatal("expected unavailable dashboard")
	}
}

func TestRenderSanitizesFilename(t *testing.T) {
	s := status.New()
	s.SetUpload("\x1b[31m\nmalicious", .25, "")
	text := Render(s.Snapshot(), false)
	if strings.Contains(text, "\x1b") || strings.Contains(text, "\nmalicious") || !strings.Contains(text, "25%") {
		t.Fatal(text)
	}
}

func TestStaleSocketRecoveryAndSafeFiles(t *testing.T) {
	dir := t.TempDir()
	path := SocketPath(dir)
	if err := os.WriteFile(path, []byte("important"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Serve(dir, status.New()); err == nil {
		t.Fatal("overwrote non-socket")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "important" {
		t.Fatalf("file changed: %q %v", b, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	cleanup, err := Serve(dir, status.New())
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
}

func TestRepeatedFetchDoesNotKeepConnections(t *testing.T) {
	dir := t.TempDir()
	cleanup, err := Serve(dir, status.New())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for i := 0; i < 25; i++ {
		if _, err := Fetch(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCloseDoesNotRemoveReplacementSocket(t *testing.T) {
	dir := t.TempDir()
	closeOld, err := Serve(dir, status.New())
	if err != nil {
		t.Fatal(err)
	}
	path := SocketPath(dir)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	closeOld()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("replacement removed: %v", err)
	}
}

func TestPaintSkipsUnchangedFramesAndClearsTail(t *testing.T) {
	var output bytes.Buffer
	var previous string
	s := status.New().Snapshot()
	if err := Paint(&output, s, &previous, false); err != nil {
		t.Fatal(err)
	}
	first := output.Len()
	if first == 0 || !strings.HasSuffix(output.String(), "\x1b[J") {
		t.Fatal(output.String())
	}
	if err := Paint(&output, s, &previous, false); err != nil {
		t.Fatal(err)
	}
	if output.Len() != first {
		t.Fatal("idle dashboard repainted")
	}
	s.LogLines = []string{"updated"}
	if err := Paint(&output, s, &previous, false); err != nil {
		t.Fatal(err)
	}
	if output.Len() == first {
		t.Fatal("changed dashboard did not repaint")
	}
}
