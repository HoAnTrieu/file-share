package control

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"transfer/internal/status"
	"transfer/internal/storage"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return p
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.Write([]byte("ok"))
	})
}

func get(addr string) error {
	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func TestStartStopFreesPort(t *testing.T) {
	port := freePort(t)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	c := New(addr, okHandler(), status.New(), nil)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if err := get(addr); err != nil {
		t.Fatalf("running server: %v", err)
	}
	c.Stop()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("port still bound after Stop: %v", err)
	}
	ln.Close()
}

func TestRestartTwiceLeavesOneListener(t *testing.T) {
	port := freePort(t)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	c := New(addr, okHandler(), status.New(), nil)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Restart(); err != nil {
				t.Errorf("restart: %v", err)
			}
		}()
	}
	wg.Wait()

	if err := get(addr); err != nil {
		t.Fatalf("server not answering after restarts: %v", err)
	}
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		ln.Close()
		t.Fatal("duplicate listener: port was still bindable")
	}
}

func TestBusyPortKeepsOldServer(t *testing.T) {
	port := freePort(t)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	c := New(addr, okHandler(), status.New(), nil)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()

	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port

	if err := c.ChangePort(busyPort); err == nil {
		t.Fatal("expected busy port to fail")
	}
	if err := get(addr); err != nil {
		t.Fatalf("old server stopped after failed port change: %v", err)
	}
	if c.Port() != port {
		t.Fatalf("controller port changed to %d, want %d", c.Port(), port)
	}
}

func TestInvalidPortKeepsOldServer(t *testing.T) {
	port := freePort(t)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	c := New(addr, okHandler(), status.New(), nil)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()

	if err := c.ChangePort(80); !errors.Is(err, ErrInvalidPort) {
		t.Fatalf("expected ErrInvalidPort, got %v", err)
	}
	if err := get(addr); err != nil {
		t.Fatalf("old server stopped after invalid port: %v", err)
	}
}

func TestChangePortMovesServer(t *testing.T) {
	port := freePort(t)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	c := New(addr, okHandler(), status.New(), nil)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Stop()

	next := freePort(t)
	if err := c.ChangePort(next); err != nil {
		t.Fatal(err)
	}
	if c.Addr() != "127.0.0.1:"+strconv.Itoa(next) {
		t.Fatal("changed bind host", c.Addr())
	}
	if err := get("127.0.0.1:" + strconv.Itoa(next)); err != nil {
		t.Fatalf("new port not serving: %v", err)
	}
	if err := get(addr); err == nil {
		t.Fatal("old port still serving after successful change")
	}
}

func TestCleanupCallback(t *testing.T) {
	called := false
	c := New("127.0.0.1:0", okHandler(), status.New(), func() (storage.CleanupResult, error) {
		called = true
		return storage.CleanupResult{Expired: 1, BytesFreed: 10}, nil
	})
	res, err := c.Cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if !called || res.Total() != 1 {
		t.Fatalf("cleanup callback not used: called=%v res=%+v", called, res)
	}
}
