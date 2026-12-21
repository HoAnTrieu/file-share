package lanhttps

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// Listener owns the optional LAN HTTPS server. A nil *Listener means the
// feature is disabled.
type Listener struct {
	mu     sync.Mutex
	url    string
	server *http.Server
	ln     net.Listener
	done   chan error
	once   sync.Once
	err    error
	closed chan struct{}
}

// Start creates no files and opens no sockets when rawURL is empty.
func Start(dataDir, rawURL string, handler http.Handler) (*Listener, error) {
	addr, err := Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if !addr.IsValid() {
		return nil, nil
	}
	ln, err := net.Listen("tcp4", addr.String())
	if err != nil {
		return nil, err
	}
	tlsConfig, err := TLSConfig(dataDir, addr.Addr())
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	server := &http.Server{
		Addr:              addr.String(),
		Handler:           Wrap(addr, handler),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	l := &Listener{
		url:    "https://" + netip.AddrPortFrom(addr.Addr(), addr.Port()).String(),
		server: server,
		ln:     ln,
		done:   make(chan error, 1),
		closed: make(chan struct{}),
	}
	go func() {
		err := server.ServeTLS(ln, "", "")
		l.mu.Lock()
		l.err = err
		close(l.done)
		l.mu.Unlock()
	}()
	return l, nil
}

// URL is the configured origin and never contains certificate material.
func (l *Listener) URL() string {
	if l == nil {
		return ""
	}
	return l.url
}

// OriginsWithListener copies HTTP origins and adds LAN HTTPS only after it
// has started successfully.
func OriginsWithListener(httpOrigins []string, l *Listener) []string {
	origins := append([]string(nil), httpOrigins...)
	if l != nil && l.URL() != "" {
		origins = append(origins, l.URL())
	}
	return origins
}

// Shutdown closes the listener and waits for the serving goroutine.
func (l *Listener) Shutdown(ctx context.Context) error {
	if l == nil {
		return nil
	}
	var shutdownErr error
	l.once.Do(func() {
		defer close(l.closed)
		shutdownErr = l.server.Shutdown(ctx)
	})
	select {
	case <-l.closed:
		l.mu.Lock()
		serveErr := l.err
		l.mu.Unlock()
		if errors.Is(serveErr, http.ErrServerClosed) {
			return shutdownErr
		}
		if shutdownErr != nil {
			return shutdownErr
		}
		return serveErr
	case <-l.done:
		l.mu.Lock()
		serveErr := l.err
		l.mu.Unlock()
		if errors.Is(serveErr, http.ErrServerClosed) {
			return shutdownErr
		}
		if shutdownErr != nil {
			return shutdownErr
		}
		return serveErr
	case <-ctx.Done():
		if shutdownErr != nil {
			return shutdownErr
		}
		return ctx.Err()
	}
}

func (l *Listener) Port() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, port, err := net.SplitHostPort(l.ln.Addr().String())
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(port)
	return n
}
