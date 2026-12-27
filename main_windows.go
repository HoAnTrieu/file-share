//go:build windows

package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/app"

	"transfer/internal/config"
	"transfer/internal/control"
	"transfer/internal/gui"
	"transfer/internal/httpx"
	"transfer/internal/lanhttps"
	"transfer/internal/portcfg"
	"transfer/internal/status"
	"transfer/internal/storage"
)

//go:embed web
var webFS embed.FS

func main() {
	exe, _ := os.Executable()
	portFile := portcfg.PathNextToExe(exe)

	defaultPort := portcfg.DefaultPort
	if p, ok := portcfg.Load(portFile); ok {
		defaultPort = p
	}
	if env := os.Getenv("PORT"); env != "" {
		if n, err := strconv.Atoi(env); err == nil && portcfg.Validate(n) == nil {
			defaultPort = n
		}
	}
	defaultListen := "0.0.0.0:" + strconv.Itoa(defaultPort)
	if l := os.Getenv("LISTEN"); l != "" {
		defaultListen = l
	}

	dataDir := flag.String("data", "./data", "data directory")
	listen := flag.String("listen", defaultListen, "listen address")
	port := flag.Int("port", 0, "listen port shortcut (overrides the --listen port; default 8080)")
	baseURL := flag.String("base-url", os.Getenv("PUBLIC_URL"), "public base URL (optional)")
	adminToken := flag.String("admin-token", os.Getenv("ADMIN_TOKEN"), "admin token")
	shortExpiry := flag.Int("short-expiry-seconds", 0, "override expiry seconds (testing)")
	healthcheck := flag.Bool("healthcheck", false, "probe the local server and exit 0/1")
	flag.Parse()

	if *port > 0 {
		*listen = "0.0.0.0:" + strconv.Itoa(*port)
	}

	if *healthcheck {
		suffix := portSuffix(*listen)
		if suffix == "" {
			suffix = ":" + strconv.Itoa(portcfg.DefaultPort)
		}
		client := &http.Client{Timeout: 3 * time.Second}
		res, err := client.Get("http://127.0.0.1" + suffix + "/api/healthz")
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

	tracker := status.New()

	st, err := storage.Open(cfg.DataDir, cfg.ShortExpirySeconds)
	if err != nil {
		// No console in the GUI build: surface fatal errors on the dashboard.
		tracker.SetServer(false, err)
		tracker.Log("FATAL: " + err.Error())
		go gui.Run(tracker, gui.Actions{}, func() { os.Exit(1) })
		app.Main()
		return
	}
	limit, err := config.ParseMaxStorageBytes(os.Getenv("MAX_STORAGE_BYTES"))
	if err != nil {
		tracker.SetServer(false, err)
		tracker.Log("FATAL: " + err.Error())
		go gui.Run(tracker, gui.Actions{}, func() { os.Exit(1) })
		app.Main()
		return
	}
	st.SetMaxStorageBytes(limit)
	defer st.Close()

	srv := httpx.New(cfg, st, webFS, tracker)
	ctl := control.New(cfg.Listen, srv.Handler(), tracker, srv.RunCleanup)
	_ = ctl.Start()
	lanURL, fromEnv := os.LookupEnv("LAN_HTTPS_URL")
	if !fromEnv {
		lanURL = savedLAN(cfg.DataDir)
	}
	tlsPort := httpsPort(cfg.DataDir, lanURL)
	var lanMu sync.Mutex
	var lanListener *lanhttps.Listener
	startLAN := func() error {
		if lanListener != nil || lanURL == "" {
			return nil
		}
		l, err := startWindowsLAN(cfg.DataDir, lanURL, srv.Handler())
		if err != nil {
			return err
		}
		lanListener = l
		return nil
	}
	stopLAN := func() error {
		if lanListener == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := lanListener.Shutdown(ctx)
		lanListener = nil
		return err
	}
	refreshURLs := func() {
		var urls []string
		if ctl.Running() {
			urls = urlsForPortWithLAN(cfg.BaseURL, ctl.Port(), lanListener)
		} else if lanListener != nil {
			urls = []string{lanListener.URL()}
		}
		tracker.SetURLs(urls)
	}
	if err := startLAN(); err != nil {
		recordLANFailure(tracker, ctl.Running())
	} else if lan := lanListener; lan != nil {
		recordLANReady(tracker, ctl.Running(), lan)
	} else {
		tracker.Log("ENABLE HTTPS: " + localIP() + ":" + strconv.Itoa(tlsPort))
	}
	refreshURLs()
	if ctl.Running() {
		p := ctl.Port()
		logShare(tracker, p)
	}

	cleanup := func() {
		_, _ = srv.RunCleanup()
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
		for {
			time.Sleep(30 * time.Second)
			tracker.ClearStalled(2 * time.Minute)
		}
	}()

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for range t.C {
			srv.TickQueue()
		}
	}()

	go gui.Run(tracker, gui.Actions{
		HTTPSPort: tlsPort,
		LANActive: func() bool {
			lanMu.Lock()
			defer lanMu.Unlock()
			return lanListener != nil
		},
		ExportCA: func() error { return revealCA(cfg.DataDir) },
		ToggleLAN: func() {
			lanMu.Lock()
			defer lanMu.Unlock()
			defer refreshURLs()
			if lanListener != nil {
				snap := tracker.Snapshot()
				if snap.UploadActive+snap.DownloadActive > 0 {
					tracker.Log("Finish transfers before disabling HTTPS")
					return
				}
				if !fromEnv && saveLAN(cfg.DataDir, "") != nil {
					tracker.Log("Cannot save HTTPS setting; still enabled")
					return
				}
				lanURL = ""
				if err := stopLAN(); err != nil {
					tracker.Log("HTTPS shutdown error")
					return
				}
				tracker.Log("LAN HTTPS disabled")
			} else {
				if tlsPort == ctl.Port() {
					tracker.Log("Choose a different HTTPS port")
					return
				}
				ip := localIP()
				if raw := os.Getenv("LAN_HTTPS_URL"); raw != "" {
					addr, err := lanhttps.Parse(raw)
					if err != nil {
						tracker.Log("Invalid LAN_HTTPS_URL")
						return
					}
					ip = addr.Addr().String()
				}
				if !net.ParseIP(ip).IsPrivate() {
					tracker.Log("Connect to a private LAN first")
					return
				}
				lanURL = "https://" + ip + ":" + strconv.Itoa(tlsPort)
				if err := startLAN(); err != nil {
					lanURL = ""
					recordLANFailure(tracker, ctl.Running())
					tracker.Log("Check LAN IP, port and CA files")
					return
				}
				recordLANReady(tracker, ctl.Running(), lanListener)
				if !fromEnv && saveLAN(cfg.DataDir, lanURL) != nil {
					tracker.Log("HTTPS on; could not save preference")
				}
			}
			if fromEnv {
				tracker.Log("LAN_HTTPS_URL overrides on next launch")
			}
		},
		CurrentPort: func() int { return ctl.Port() },
		ApplyPorts: func(p, s int) error {
			lanMu.Lock()
			defer lanMu.Unlock()
			oldHTTP := ctl.Port()
			next, err := applyPorts(ctl, tracker, cfg.DataDir, srv.Handler(), lanListener, p, s)
			if err != nil {
				return err
			}
			lanListener = next
			lanURL = next.URL()
			tlsPort = s
			if p != oldHTTP {
				srv.ResetQueue()
			}
			if !fromEnv {
				if saveHTTPSPort(cfg.DataDir, s) != nil || saveLAN(cfg.DataDir, lanURL) != nil {
					tracker.Log("Cannot save HTTPS settings")
				}
			} else {
				tracker.Log("LAN_HTTPS_URL overrides on next launch")
			}
			if err := portcfg.Save(portFile, p); err != nil {
				tracker.Log("error: save port: " + err.Error())
			}
			refreshURLs()
			if next != nil {
				recordLANReady(tracker, ctl.Running(), next)
			} else {
				tracker.Log("HTTPS off; port " + strconv.Itoa(s))
			}
			logShare(tracker, p)
			return nil
		},
		Restart: func() error {
			lanMu.Lock()
			defer lanMu.Unlock()
			defer refreshURLs()
			if err := stopLAN(); err != nil {
				return err
			}
			if err := ctl.Restart(); err != nil {
				if startErr := startLAN(); startErr != nil {
					recordLANFailure(tracker, ctl.Running())
				}
				return err
			}
			srv.ResetQueue()
			if err := startLAN(); err != nil {
				recordLANFailure(tracker, ctl.Running())
			} else if lan := lanListener; lan != nil {
				recordLANReady(tracker, ctl.Running(), lan)
			}
			return nil
		},
		Cleanup: func() (storage.CleanupResult, error) { return ctl.Cleanup() },
	}, func() {
		lanMu.Lock()
		_ = stopLAN()
		ctl.Stop()
		st.Close()
		os.Exit(0)
	})
	app.Main()
}

func urlsForPort(baseURL string, port int) []string {
	suffix := ":" + strconv.Itoa(port)
	urls := make([]string, 0, 3)
	if strings.HasPrefix(baseURL, "https://") {
		urls = append(urls, strings.TrimRight(baseURL, "/"))
	}
	urls = append(urls, "http://localhost"+suffix)
	return urls
}

func urlsForPortWithLAN(baseURL string, port int, lan *lanhttps.Listener) []string {
	urls := urlsForPort(baseURL, port)
	if lan != nil {
		return append([]string{lan.URL()}, urls...)
	}
	return urls
}

func recordLANFailure(tracker *status.Tracker, running bool) {
	tracker.SetServer(running, fmt.Errorf("LAN HTTPS unavailable"))
	tracker.Log("HTTPS failed: check LAN IP, port or CA")
}

func recordLANReady(tracker *status.Tracker, running bool, lan *lanhttps.Listener) {
	if running {
		tracker.SetServer(true, nil)
	}
	tracker.Log("LAN HTTPS: " + lan.URL())
	tracker.Log("EXPORT CA: verify & trust ca.crt on clients")
	tracker.Log("Allow HTTPS on private networks only")
}

func logShare(tracker *status.Tracker, port int) {
	tracker.Log("This PC: http://localhost:" + strconv.Itoa(port))
}

func portSuffix(listen string) string {
	if i := strings.LastIndexByte(listen, ':'); i >= 0 {
		return listen[i:]
	}
	return ""
}

// localIP returns the most likely LAN IPv4 address. It ranks real private
// ranges above VPN/virtual adapters so the dashboard does not advertise
// Tailscale, WSL, Docker, or VMware addresses first.
func localIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	best, bestScore := "", -1000
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		virtual := false
		for _, hint := range []string{"vethernet", "vmware", "virtualbox", "tailscale", "docker", "wsl", "hyper-v", "loopback", "vpn"} {
			if strings.Contains(name, hint) {
				virtual = true
				break
			}
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue
			}
			ip := ip4.String()
			score := 0
			switch {
			case strings.HasPrefix(ip, "192.168."):
				score = 100
			case strings.HasPrefix(ip, "10."):
				score = 80
			case is172Private(ip):
				score = 70
			case strings.HasPrefix(ip, "100.64."), strings.HasPrefix(ip, "100.65."):
				score = 20 // CGNAT / Tailscale
			default:
				score = 10
			}
			if virtual {
				score -= 50
			}
			if score > bestScore {
				best, bestScore = ip, score
			}
		}
	}
	return best
}

func is172Private(ip string) bool {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 || parts[0] != "172" {
		return false
	}
	b, err := strconv.Atoi(parts[1])
	return err == nil && b >= 16 && b <= 31
}
