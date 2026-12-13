package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"transfer/internal/status"
	"transfer/internal/storage"
)

var ErrInvalidPort = errors.New("port must be between 1024 and 65535")

// Controller owns the HTTP listener so start, stop, restart and port changes
// cannot race each other.
type Controller struct {
	mu      sync.Mutex
	addr    string
	handler http.Handler
	tracker *status.Tracker
	cleanup func() (storage.CleanupResult, error)

	ln      net.Listener
	srv     *http.Server
	done    chan struct{}
	running bool
}

func New(addr string, handler http.Handler, tracker *status.Tracker, cleanup func() (storage.CleanupResult, error)) *Controller {
	return &Controller{addr: addr, handler: handler, tracker: tracker, cleanup: cleanup}
}

func (c *Controller) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return nil
	}
	if p := addrPort(c.addr); p > 0 && portBusy(p) {
		err := fmt.Errorf("port %d in use", p)
		c.failLocked(err)
		return err
	}
	ln, err := net.Listen("tcp", c.addr)
	if err != nil {
		c.failLocked(err)
		return err
	}
	c.startWithListenerLocked(ln)
	return nil
}

func (c *Controller) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
}

func (c *Controller) Restart() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tracker != nil {
		c.tracker.SetRestarting(true)
		c.tracker.Log("server restarting")
	}
	c.stopLocked()
	err := c.startLocked(c.addr)
	if c.tracker != nil {
		c.tracker.SetRestarting(false)
	}
	return err
}

// ChangePort pre-binds the new port before stopping the old server. A busy or
// invalid port therefore leaves the existing server running.
func (c *Controller) ChangePort(port int) error {
	if port < 1024 || port > 65535 {
		c.mu.Lock()
		if c.tracker != nil {
			c.tracker.SetServer(c.running, ErrInvalidPort)
			c.tracker.Log(fmt.Sprintf("error: port %d invalid", port))
		}
		c.mu.Unlock()
		return ErrInvalidPort
	}
	addr := "0.0.0.0:" + strconv.Itoa(port)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running && c.addr == addr {
		if c.tracker != nil {
			c.tracker.SetServer(true, nil)
		}
		return nil
	}
	if portBusy(port) {
		if c.tracker != nil {
			c.tracker.SetServer(c.running, fmt.Errorf("port %d in use", port))
			c.tracker.Log(fmt.Sprintf("error: port %d in use", port))
		}
		return fmt.Errorf("port %d in use", port)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if c.tracker != nil {
			c.tracker.SetServer(c.running, err)
			c.tracker.Log(fmt.Sprintf("error: port %d in use", port))
		}
		return err
	}
	c.stopLocked()
	c.addr = addr
	c.startWithListenerLocked(ln)
	if c.tracker != nil {
		c.tracker.Log(fmt.Sprintf("port changed to %d", port))
	}
	return nil
}

func (c *Controller) Cleanup() (storage.CleanupResult, error) {
	if c.cleanup == nil {
		return storage.CleanupResult{}, errors.New("cleanup unavailable")
	}
	return c.cleanup()
}

func (c *Controller) Addr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addr
}

func (c *Controller) ListenAddr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ln != nil {
		return c.ln.Addr().String()
	}
	return ""
}

func (c *Controller) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

func (c *Controller) Port() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	addr := c.addr
	if c.ln != nil {
		addr = c.ln.Addr().String()
	}
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func (c *Controller) startLocked(addr string) error {
	if p := addrPort(addr); p > 0 && portBusy(p) {
		err := fmt.Errorf("port %d in use", p)
		c.failLocked(err)
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		c.failLocked(err)
		return err
	}
	c.startWithListenerLocked(ln)
	return nil
}

func addrPort(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// portBusy catches cases where Windows allows a second bind (for example an
// existing portproxy on 0.0.0.0) but incoming traffic would be ambiguous.
func portBusy(port int) bool {
	if port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 400*time.Millisecond)
	if err == nil {
		conn.Close()
		return true
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return true
	}
	return false
}

func (c *Controller) startWithListenerLocked(ln net.Listener) {
	if strings.HasSuffix(c.addr, ":0") {
		c.addr = ln.Addr().String()
	}
	srv := &http.Server{Handler: c.handler,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
	done := make(chan struct{})
	c.ln = ln
	c.srv = srv
	c.done = done
	c.running = true
	if c.tracker != nil {
		c.tracker.SetServer(true, nil)
		c.tracker.Log("server started on " + c.addr)
	}
	go func() {
		err := srv.Serve(ln)
		close(done)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && c.tracker != nil {
			c.tracker.SetServer(false, err)
			c.tracker.Log("error: " + err.Error())
		}
	}()
}

func (c *Controller) stopLocked() {
	if !c.running {
		return
	}
	srv, done := c.srv, c.done
	c.running = false
	c.srv = nil
	c.ln = nil
	c.done = nil

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = srv.Shutdown(ctx)
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	if c.tracker != nil {
		c.tracker.SetServer(false, nil)
	}
}

func (c *Controller) failLocked(err error) {
	if c.tracker != nil {
		c.tracker.SetServer(false, err)
		c.tracker.Log("error: " + err.Error())
	}
}
