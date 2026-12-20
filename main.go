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
		MaxUploadSize:      10 * 1024 * 1024 * 1024,
		DefaultExpiryDays:  7,
		TrustProxy:         os.Getenv("TRUST_PROXY") == "1",
		MaxUploads:         config.EnvInt("MAX_UPLOADS", 1, 1, 4),
		MaxDownloads:       config.EnvInt("MAX_DOWNLOADS", 1, 1, 4),
		Version:            version,
		CompressionMode:    config.CompressionMode(os.LookupEnv("COMPRESS")),
	}

	st, err := storage.Open(cfg.DataDir, cfg.ShortExpirySeconds)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	tracker := status.New()
	if cfg.BaseURL != "" {
		tracker.SetURLs([]string{strings.TrimRight(cfg.BaseURL, "/")})
	} else if _, p, err := net.SplitHostPort(cfg.Listen); err == nil {
		tracker.SetURLs([]string{"http://localhost:" + p + " (inside container; use server IP from LAN)"})
	}
	srv := httpx.New(cfg, st, webFS, tracker)
	closeDash, err := dashboard.Serve(cfg.DataDir, tracker)
	if err != nil {
		log.Fatal(err)
	}
	defer closeDash()
	log.Printf("transfer %s (e2ee-v1) listening on http://%s", cfg.Version, cfg.Listen)
	log.Printf("data dir: %s", cfg.DataDir)
	if cfg.BaseURL != "" {
		log.Printf("base url: %s", cfg.BaseURL)
	}

	cleanup := func() {
		res, err := srv.RunCleanup()
		if err != nil {
			log.Printf("cleanup error: %v", err)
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

	hs := &http.Server{Addr: cfg.Listen, Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatal(err)
	}
	tracker.SetServer(true, nil)
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		log.Printf("shutting down")
		tracker.SetServer(false, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(ctx)
	}()
	if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

// terminalOutput prevents escape sequences in piped output and CasaOS logs.
func terminalOutput(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
