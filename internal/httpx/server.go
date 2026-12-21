package httpx

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"hash"
	"hash/fnv"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"transfer/internal/config"
	"transfer/internal/queue"
	"transfer/internal/status"
	"transfer/internal/storage"
)

const defaultChunkSize = 4 * 1024 * 1024

type Server struct {
	cfg       config.Config
	st        *storage.Store
	web       fs.FS
	tracker   *status.Tracker
	rl        *rateLimiter
	q         *queue.Manager
	partLocks [256]sync.Mutex // bounded striped locks for per-transfer commits
	resumes   resumeCache
}

func (s *Server) partLock(id string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return &s.partLocks[h.Sum32()%uint32(len(s.partLocks))]
}

func New(cfg config.Config, st *storage.Store, web fs.FS, tracker *status.Tracker) *Server {
	cfg.CompressionMode = config.CompressionMode(cfg.CompressionMode, true)
	tracker.SetCompressionMode(cfg.CompressionMode)
	var logf func(string)
	if tracker != nil {
		logf = tracker.Log
	}
	return &Server{
		cfg:     cfg,
		st:      st,
		web:     web,
		tracker: tracker,
		rl:      &rateLimiter{hits: map[string][]time.Time{}},
		q:       queue.New(cfg.MaxUploads, cfg.MaxDownloads, logf),
	}
}

func (s *Server) chunkSize() int {
	if s.cfg.ChunkSize > 0 {
		return s.cfg.ChunkSize
	}
	return defaultChunkSize
}

func (s *Server) maxRecordSize() int64 {
	return int64(s.chunkSize()) + int64(storage.GzipOverhead) + int64(storage.EncryptionOverhead)
}

func (s *Server) logicalTotal(count int) int64 {
	return int64(count) * int64(s.chunkSize())
}

func (s *Server) buildVersion() string {
	if s.cfg.Version == "" {
		return "dev"
	}
	return s.cfg.Version
}

func (s *Server) injectVersion(data []byte) []byte {
	return bytes.Replace(data, []byte("{{VERSION}}"), []byte(s.buildVersion()), 1)
}

func (s *Server) syncQueue() {
	if s.tracker == nil {
		return
	}
	c := s.q.Counts()
	s.tracker.SetQueue(c.UploadActive, c.UploadWaiting, c.DownloadActive, c.DownloadWaiting)
	s.tracker.Record(status.Metrics{QueueNS: s.q.WaitTime().Nanoseconds()})
}

// TickQueue expires stale leases/tickets and refreshes the dashboard counts.
func (s *Server) TickQueue() {
	s.q.Tick(time.Now())
	s.syncQueue()
}

// ResetQueue releases every slot and clears tickets (restart/port change).
func (s *Server) ResetQueue() {
	s.q.Clear()
	s.syncQueue()
}

// RunCleanup is the single cleanup entry point used by the startup janitor,
// the interval janitor, and the Windows CLEAN button.
func (s *Server) RunCleanup() (storage.CleanupResult, error) {
	start := time.Now()
	defer func() { s.tracker.Record(status.Metrics{CleanupNS: time.Since(start).Nanoseconds(), Cleanups: 1}) }()
	res, err := s.st.CleanupWithLock(time.Now(), func(id string) func() {
		mu := s.partLock(id)
		mu.Lock()
		return mu.Unlock
	})
	if err != nil {
		if s.tracker != nil {
			s.tracker.Log("cleanup failed")
		}
		return res, err
	}
	if res.Total() > 0 && s.tracker != nil {
		s.tracker.Log(fmt.Sprintf("cleanup: removed %d items, freed %.1f MB",
			res.Total(), float64(res.BytesFreed)/(1024*1024)))
	}
	s.q.Reconcile(func(id string) bool {
		_, err := s.st.GetTransfer(id)
		return err == nil
	})
	s.syncQueue()
	return res, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	webSub, _ := fs.Sub(s.web, "web")
	fileSrv := http.FileServer(http.FS(webSub))
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/d/", s.handleDownloadPage)
	mux.Handle("/assets/", noCache(http.StripPrefix("/assets/", fileSrv)))
	// API...
	mux.HandleFunc("/api/uploads", s.handleUploads)
	mux.HandleFunc("/api/uploads/", s.handleUploadByID)
	mux.HandleFunc("/api/downloads/", s.handleDownload)
	mux.HandleFunc("/api/queue/status", s.handleQueueStatus)
	mux.HandleFunc("/api/queue/", s.handleQueueTicket)
	mux.HandleFunc("/api/admin/uploads", s.handleAdminUploads)
	mux.HandleFunc("/api/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "version": s.buildVersion()})
	})
	return withSecurity(mux, s.cfg.BaseURL)
}

const htmlCSP = "default-src 'self'; script-src 'self'; worker-src 'self'; connect-src 'self'; " +
	"img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; media-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// withSecurity removes CORS wildcard access, rejects cross-origin API calls,
// prevents caching of API secrets, and sets conservative browser headers.
func withSecurity(h http.Handler, baseURL string) http.Handler {
	publicHost := ""
	if u, err := url.Parse(baseURL); err == nil && u.Scheme == "https" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
		publicHost = u.Host
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(r, publicHost) {
				jsonErr(w, "forbidden", "cross-origin request not allowed", http.StatusForbidden)
				return
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request, publicHost string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // CLI clients have no Origin; capabilities remain required.
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Path != "" || u.ForceQuery || len(r.Header.Values("Origin")) != 1 {
		return false
	}
	// A tunnel may rewrite Host. Trust only the explicitly configured HTTPS
	// authority, never a client-supplied X-Forwarded-Host.
	if strings.EqualFold(u.Host, publicHost) {
		return u.Scheme == "https"
	}
	return strings.EqualFold(u.Host, r.Host) && (u.Scheme == "https" || (r.TLS == nil && u.Scheme == "http"))
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
		h.ServeHTTP(w, r)
	})
}

func setHTMLSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", htmlCSP)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	setHTMLSecurityHeaders(w)
	if r.URL.Path != "/" {
		data, err := fs.ReadFile(s.web, "web/404.html")
		if err != nil {
			http.Error(w, "not found", 404)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(404)
		w.Write(s.injectVersion(data))
		return
	}
	data, err := fs.ReadFile(s.web, "web/index.html")
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.injectVersion(data))
}

func (s *Server) handleDownloadPage(w http.ResponseWriter, r *http.Request) {
	setHTMLSecurityHeaders(w)
	data, err := fs.ReadFile(s.web, "web/d.html")
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.injectVersion(data))
}

func (s *Server) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	c := s.q.Counts()
	writeJSON(w, 200, map[string]any{
		"upload": map[string]int{
			"active": c.UploadActive, "waiting": c.UploadWaiting, "capacity": c.UploadCapacity,
		},
		"download": map[string]int{
			"active": c.DownloadActive, "waiting": c.DownloadWaiting, "capacity": c.DownloadCapacity,
		},
	})
	s.syncQueue()
}

func (s *Server) handleQueueTicket(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/queue/")
	if id == "" || strings.Contains(id, "/") {
		http.Error(w, "not found", 404)
		return
	}
	switch r.Method {
	case http.MethodGet:
		st, err := s.q.Status(id)
		s.syncQueue()
		if err != nil {
			writeJSON(w, 410, map[string]any{"state": "expired"})
			return
		}
		writeJSON(w, 200, st)
	case http.MethodDelete:
		s.q.Cancel(id)
		s.syncQueue()
		w.WriteHeader(204)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handleAdminUploads(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AdminToken == "" {
		jsonErr(w, "forbidden", "admin interface disabled", http.StatusForbidden)
		return
	}
	if !s.adminAuthorized(r) {
		jsonErr(w, "unauthorized", "admin token required", 401)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	limit, offset := adminListWindow(r)
	list, err := s.st.ListTransferSummaries(limit, offset)
	if err != nil {
		serverError(w)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		out = append(out, map[string]any{
			"uploadId":        t.ID,
			"status":          t.Status,
			"count":           t.Count,
			"compressionMode": t.CompressionMode,
			"size":            t.Size,
			"expiresAt":       t.ExpiresAt,
			"expiryDays":      t.ExpiryDays,
			"createdAt":       t.CreatedAt,
			"updatedAt":       t.UpdatedAt,
			"downloads":       t.DownloadCount,
			"downloadLimit":   t.DownloadLimit,
		})
	}
	writeJSON(w, 200, out)
}

// adminListWindow parses bounded pagination: limit defaults to 100, is capped
// at 200, and non-positive/invalid values fall back to the default; negative or
// invalid offsets become zero. The response remains a JSON array of summaries
// ordered newest first (created_at DESC, id DESC).
func adminListWindow(r *http.Request) (limit, offset int) {
	limit = storage.DefaultTransferListLimit
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
			if limit > storage.MaxTransferListLimit {
				limit = storage.MaxTransferListLimit
			}
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	return limit, offset
}

func (s *Server) adminAuthorized(r *http.Request) bool {
	if s.cfg.AdminToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.AdminToken)) == 1
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i >= 0 {
				xff = xff[:i]
			}
			if ip, err := netip.ParseAddr(strings.TrimSpace(xff)); err == nil {
				return ip.Unmap().String()
			}
		}
		if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return ip.Unmap().String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return host
}

// Keep storage paths, SQL errors and capacity details out of public responses.
func serverError(w http.ResponseWriter) {
	jsonErr(w, "server_error", "internal server error", http.StatusInternalServerError)
}

func insufficientStorage(w http.ResponseWriter) {
	jsonErr(w, "insufficient_storage", "insufficient storage", http.StatusInsufficientStorage)
}

func jsonErr(w http.ResponseWriter, code, msg string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// parseSingleRange accepts exactly one HTTP byte range. Invalid or unsupported
// range syntax is rejected instead of silently returning the wrong bytes.
func parseSingleRange(value string, size int64) (start, end int64, ranged, valid bool) {
	if value == "" {
		return 0, size - 1, false, size > 0
	}
	if size <= 0 || !strings.HasPrefix(value, "bytes=") || strings.Contains(value, ",") {
		return 0, 0, true, false
	}
	fields := strings.Split(value[len("bytes="):], "-")
	if len(fields) != 2 || fields[0] == "" && fields[1] == "" {
		return 0, 0, true, false
	}
	if fields[0] == "" {
		suffix, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || suffix == 0 {
			return 0, 0, true, false
		}
		if suffix >= uint64(size) {
			return 0, size - 1, true, true
		}
		return size - int64(suffix), size - 1, true, true
	}
	a, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || a < 0 || a >= size {
		return 0, 0, true, false
	}
	b := size - 1
	if fields[1] != "" {
		parsed, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || parsed < a {
			return 0, 0, true, false
		}
		if parsed < b {
			b = parsed
		}
	}
	return a, b, true, true
}

type hasher struct {
	h hash.Hash
}

func newHasher() *hasher {
	return &hasher{h: sha256.New()}
}

func (h *hasher) Write(b []byte) (int, error) { return h.h.Write(b) }
func (h *hasher) SumHex() string {
	return fmt.Sprintf("%x", h.h.Sum(nil))
}

// NewResumeToken returns a random opaque continuation token.
func newResumeToken() string { return rand.Text() }

func quoteETag(hexDigest string) string {
	if hexDigest == "" {
		return ""
	}
	return `"` + hexDigest + `"`
}
