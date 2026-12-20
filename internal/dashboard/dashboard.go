//go:build !windows

// Package dashboard serves read-only status to a CLI inside the same container.
// It does not expose an HTTP port or admin operations.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"transfer/internal/status"
)

const SocketName = "dashboard.sock"

func SocketPath(dataDir string) string { return filepath.Join(dataDir, SocketName) }

// Serve creates a private Unix socket. An existing live socket is never
// replaced: that would hide a second running server using the same data dir.
func Serve(dataDir string, tracker *status.Tracker) (func(), error) {
	path := SocketPath(dataDir)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("dashboard path is not a socket: %s", path)
		}
		c, dialErr := net.DialTimeout("unix", path, time.Second)
		if dialErr == nil {
			c.Close()
			return nil, fmt.Errorf("dashboard already running at %s", path)
		}
		// Permission errors do not prove a socket is stale.
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Go's UnixListener.Close unlinks the pathname by default. We manage
	// cleanup ourselves to avoid deleting a newer listener's socket.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0600); err != nil {
		listener.Close()
		os.Remove(path)
		return nil, err
	}
	owned, err := os.Lstat(path)
	if err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /snapshot", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		s := tracker.Snapshot()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		s.HeapBytes = mem.HeapAlloc
		s.Goroutines = runtime.NumGoroutine()
		db := filepath.Join(dataDir, "meta.sqlite")
		if f, err := os.Stat(db); err == nil {
			s.DBBytes = f.Size()
		}
		if f, err := os.Stat(db + "-wal"); err == nil {
			s.WALBytes = f.Size()
		}
		_ = json.NewEncoder(w).Encode(s)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	var once sync.Once
	return func() {
		once.Do(func() {
			// Close the listener without unlinking a pathname that another process
			// might have created after ours was replaced.
			_ = listener.Close()
			_ = srv.Close()
			// A replacement server may have claimed the pathname after this
			// listener closed; never unlink a different socket.
			if info, err := os.Lstat(path); err == nil && os.SameFile(info, owned) {
				_ = os.Remove(path)
			}
		})
	}, nil
}

func Fetch(ctx context.Context, dataDir string) (status.Snapshot, error) {
	path := SocketPath(dataDir)
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://dashboard/snapshot", nil)
	if err != nil {
		return status.Snapshot{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return status.Snapshot{}, fmt.Errorf("dashboard unavailable (is the server running with the same data directory?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return status.Snapshot{}, fmt.Errorf("dashboard returned %s", resp.Status)
	}
	var snap status.Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return snap, err
	}
	return snap, nil
}

func Render(s status.Snapshot, color bool) string {
	// Treat all status fields as untrusted terminal text (file names, URLs and
	// log lines may originate in requests).
	green := func(v string) string { return v }
	if color {
		green = func(v string) string { return "\x1b[1;92m" + v + "\x1b[0m" }
	}
	state := "STOPPED"
	if s.ServerRunning {
		state = "READY"
		if s.UploadActive+s.DownloadActive > 0 {
			state = "BUSY"
		}
	}
	if s.ServerError != "" {
		state = "ERROR: " + safe(s.ServerError, 80)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s  [%s]\n", green("TRANSFER.EXE  //  LINUX"), state)
	fmt.Fprintln(&out, "────────────────────────────────────────────────")
	fmt.Fprintf(&out, "UP   active %d  waiting %d     DOWN active %d  waiting %d\n",
		s.UploadActive, s.UploadWaiting, s.DownloadActive, s.DownloadWaiting)
	fmt.Fprintf(&out, "UPLOAD   %s\nDOWNLOAD %s\n", progress(s.UploadName, s.UploadProgress), progress(s.DownloadName, s.DownloadProgress))
	m := s.Metrics
	c := s.Stored
	fmt.Fprintf(&out, "COMPRESS %s since start  raw=%d gzip=%d  original=%d stored=%d saved=%d B\n", safe(s.CompressionMode, 12), c.RawParts, c.GzipParts, c.OriginalBytes, c.StoredBytes, c.OriginalBytes-c.StoredBytes)
	fmt.Fprintf(&out, "UPTIME %s  heap %d KiB  goroutines %d  SQLite/WAL %d/%d KiB\n", time.Duration(s.UptimeSec)*time.Second, s.HeapBytes/1024, s.Goroutines, s.DBBytes/1024, s.WALBytes/1024)
	fmt.Fprintf(&out, "BYTES original/wire  UP %d/%d  DOWN %d/%d  retries %d  interrupted %d\n", m.UploadOriginal, m.UploadWire, m.DownloadOriginal, m.DownloadWire, m.Retries, m.Interrupted)
	fmt.Fprintf(&out, "TOTAL ms  queue %d  write %d  verify %d  cleanup %d (%d runs)\n", m.QueueNS/1e6, m.WriteNS/1e6, m.VerifyNS/1e6, m.CleanupNS/1e6, m.Cleanups)
	fmt.Fprintf(&out, "HTTP ms  body read %d  response write %d  upload timeouts %d\n", m.ReceiveNS/1e6, m.SendNS/1e6, m.UploadTimeouts)
	if len(s.URLs) > 0 {
		fmt.Fprintf(&out, "OPEN     %s\n", safe(s.URLs[0], 160))
	}
	fmt.Fprintln(&out, "────────────────────────────────────────────────")
	fmt.Fprintln(&out, "RECENT EVENTS")
	for _, line := range s.LogLines {
		fmt.Fprintf(&out, "  %s\n", safe(line, 120))
	}
	fmt.Fprintln(&out, "Dashboard is read-only; server logs: docker logs transfer")
	return out.String()
}

// Paint redraws only when content changes, avoiding terminal flicker and
// needless SSH traffic on idle servers. The alternate screen is owned by the
// caller; the one-shot output never uses terminal controls.
func Paint(w io.Writer, s status.Snapshot, previous *string, color bool) error {
	next := Render(s, color)
	next += "Ctrl+C to exit dashboard (server keeps running)\n"
	if next == *previous {
		return nil
	}
	if _, err := io.WriteString(w, "\x1b[H"+next+"\x1b[J"); err != nil {
		return err
	}
	*previous = next
	return nil
}

func progress(name string, value float64) string {
	if value < 0 || name == "" {
		return "[····················] idle"
	}
	if value > 1 {
		value = 1
	}
	n := int(value * 20)
	// Do not print control sequences or multiline filenames to a terminal.
	name = safe(name, 30)
	return fmt.Sprintf("[%s%s] %3.0f%% %s", strings.Repeat("#", n), strings.Repeat("·", 20-n), value*100, name)
}

func safe(name string, max int) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\x1b' {
			return ' '
		}
		return r
	}, name)
	if len([]rune(name)) > max {
		name = string([]rune(name)[:max-1]) + "…"
	}
	return name
}
