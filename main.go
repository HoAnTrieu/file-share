//go:build !windows

package main

import (
	"context"
	"embed"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"transfer/internal/config"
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
	flag.Parse()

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
	}

	st, err := storage.Open(cfg.DataDir, cfg.ShortExpirySeconds)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	tracker := status.New()
	srv := httpx.New(cfg, st, webFS, tracker)
	log.Printf("transfer listening on http://%s", cfg.Listen)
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

	hs := &http.Server{Addr: cfg.Listen, Handler: srv.Handler()}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		log.Printf("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(ctx)
	}()
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
