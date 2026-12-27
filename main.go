//go:build !windows

package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"transfer/internal/config"
	"transfer/internal/dashboard"
	"transfer/internal/httpx"
	"transfer/internal/lanhttps"
	"transfer/internal/status"
	"transfer/internal/storage"
)

//go:embed web
var webFS embed.FS

func main() {
	dataDir := flag.String("data", "./data", "data directory")
	defaultListen := os.Getenv("LISTEN")
	if defaultListen == "" {
		defaultListen = "0.0.0.0:18080"
		if p := os.Getenv("PORT"); p != "" {
			defaultListen = "0.0.0.0:" + p
		}
	}
	listen := flag.String("listen", defaultListen, "listen address")
	port := flag.Int("port", 0, "listen port shortcut (overrides the --listen port; default 18080)")
	baseURL := flag.String("base-url", os.Getenv("PUBLIC_URL"), "public base URL (optional)")
	adminToken := flag.String("admin-token", os.Getenv("ADMIN_TOKEN"), "admin token")
	shortExpiry := flag.Int("short-expiry-seconds", 0, "override expiry seconds (testing)")
	healthcheck := flag.Bool("healthcheck", false, "probe the local server and exit 0/1")
	dash := flag.Bool("dashboard", false, "show read-only local CLI dashboard")
	dashOnce := flag.Bool("dashboard-once", false, "print one dashboard snapshot and exit")
	flag.Parse()
	if *dash || *dashOnce {
		path := *dataDir
		if path == "./data" && os.Getenv("DATA_DIR") != "" {
			path = os.Getenv("DATA_DIR")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		interactive := *dash && os.Getenv("TERM") != "dumb" && terminalOutput(os.Stdout)
		if *dash && !interactive {
			log.Fatal("live dashboard requires an ANSI terminal; use docker exec -it or --dashboard-once for scripts")
		}
		var previous string
		if interactive {
			fmt.Print("\x1b[?1049h\x1b[?25l")
			defer fmt.Print("\x1b[?25h\x1b[?1049l")
		}
		show := func() error {
			snap, err := dashboard.Fetch(ctx, path)
			if err != nil {
				return err
			}
			if interactive {
				return dashboard.Paint(os.Stdout, snap, &previous, os.Getenv("NO_COLOR") == "")
			}
			fmt.Print(dashboard.Render(snap, false))
			return nil
		}
		if err := show(); err != nil {
			log.Fatal(err)
		}
		if *dashOnce {
			return
		}
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := show(); err != nil {
					if ctx.Err() == nil {
						log.Print(err)
					}
					return
				}
			}
		}
	}

	if *port > 0 {
		*listen = "0.0.0.0:" + strconv.Itoa(*port)
	}

	if *healthcheck {
		url := os.Getenv("HEALTHCHECK_URL")
		if url == "" {
			_, p, err := net.SplitHostPort(*listen)
			if err != nil || p == "" {
				p = "18080"
			}
			url = "http://127.0.0.1:" + p + "/api/healthz"
		}
		client := &http.Client{Timeout: 3 * time.Second}
		res, err := client.Get(url)
		if err != nil {
			os.Exit(1)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}

	cfg := config.Config{
		DataDir:            *dataDir,
		Listen:             *listen,
		BaseURL:            *baseURL,
		AdminToken:         *adminToken,
		ShortExpirySeconds: *shortExpiry,
		ChunkSize:          4 * 1024 * 1024,
		TrustProxy:         os.Getenv("TRUST_PROXY") == "1",
		MaxUploads:         config.EnvInt("MAX_UPLOADS", 1, 1, 4),
		MaxDownloads:       config.EnvInt("MAX_DOWNLOADS", 1, 1, 4),
		Version:            version,
		CompressionMode:    config.CompressionMode(os.LookupEnv("COMPRESS")),
	}
	var err error
	cfg.MaxStorageBytes, err = config.ParseMaxStorageBytes(os.Getenv("MAX_STORAGE_BYTES"))
	if err != nil {
		log.Fatal(err)
	}

	lan, err := lanhttps.Parse(os.Getenv("LAN_HTTPS_URL"))
	if err != nil {
		log.Fatal(err)
	}
	st, err := storage.Open(cfg.DataDir, cfg.ShortExpirySeconds)
	if err != nil {
		log.Fatal(err)
	}
	st.SetAdmissionConfig(cfg.MaxStorageBytes, int64(cfg.ChunkSize))
	defer st.Close()

	tracker := status.New()
	var urls []string
	if cfg.BaseURL != "" {
		urls = append(urls, strings.TrimRight(cfg.BaseURL, "/"))
	} else if _, p, err := net.SplitHostPort(cfg.Listen); err == nil {
		urls = append(urls, "http://localhost:"+p+" (inside container)")
	}
	srv := httpx.New(cfg, st, webFS, tracker)
	handler := srv.Handler()
	hs := newHTTPServer(cfg.Listen, handler)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatal(err)
	}
	var secure *http.Server
	var tlsLn net.Listener
	if lan.IsValid() {
		// Docker publishes the port on the host's private IP. That IP does
		// not belong to the container's network namespace.
		secure = newHTTPServer(":"+strconv.Itoa(int(lan.Port())), lanhttps.Wrap(lan, handler))
		tlsLn, err = net.Listen("tcp4", secure.Addr)
		if err != nil {
			log.Fatal("cannot bind LAN HTTPS port; choose a free port distinct from HTTP")
		}
		secure.TLSConfig, err = lanhttps.TLSConfig(cfg.DataDir, lan.Addr())
		if err != nil {
			log.Fatal("LAN HTTPS initialization failed; check clock, CA files and permissions")
		}
		urls = append([]string{"https://" + lan.String()}, urls...)
	}
	tracker.SetURLs(urls)
	closeDash, err := dashboard.Serve(cfg.DataDir, tracker)
	if err != nil {
		log.Fatal(err)
	}
	defer closeDash()
	log.Printf("transfer %s (e2ee-v1) listening on http://%s", cfg.Version, cfg.Listen)

	cleanup := func() {
		res, err := srv.RunCleanup()
		if err != nil {
			log.Print("cleanup failed")
			return
		}
		if res.Total() > 0 {
			log.Printf("cleanup: removed %d items, freed %.1f MB",
				res.Total(), float64(res.BytesFreed)/(1024*1024))
		}
	}
	cleanup()
	go func() {
		t := time.NewTicker(storage.CleanupInterval)
		defer t.Stop()
		for range t.C {
			cleanup()
		}
	}()
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for range t.C {
			srv.TickQueue()
			tracker.ClearStalled(2 * time.Minute)
		}
	}()

	run, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tracker.SetServer(true, nil)
	failed := make(chan error, 2)
	go func() { failed <- hs.Serve(ln) }()
	if secure != nil {
		go func() { failed <- secure.ServeTLS(tlsLn, "", "") }()
		log.Printf("LAN HTTPS: https://%s (publish %s:%d:%d on the Docker host)", lan, lan.Addr(), lan.Port(), lan.Port())
		log.Printf("Verify and export only the public CA: %s/lan-tls/ca.crt", cfg.DataDir)
	} else {
		log.Print("LAN HTTPS off. Use docker-compose.lan.yml with LAN_IP set to the host private IPv4, or configure LAN_HTTPS_URL and its port mapping.")
	}
	select {
	case <-run.Done():
	case err := <-failed:
		log.Fatalf("listener failed: %v", err)
	}
	log.Print("shutting down")
	tracker.SetServer(false, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if secure != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = secure.Shutdown(ctx)
		}()
		defer func() { <-done }()
	}
	_ = hs.Shutdown(ctx)
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
}

// terminalOutput prevents escape sequences in piped output and CasaOS logs.
func terminalOutput(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
