package httpx

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"transfer/internal/config"
	"transfer/internal/queue"
	"transfer/internal/status"
	"transfer/internal/storage"
)

type Server struct {
	cfg       config.Config
	st        *storage.Store
	web       fs.FS
	tracker   *status.Tracker
	rl        *rateLimiter
	q         *queue.Manager
	partLocks [256]sync.Mutex // bounded striped locks for writes and completion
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
	res, err := s.st.Cleanup(time.Now())
	if err != nil {
		if s.tracker != nil {
			s.tracker.Log("cleanup error: " + err.Error())
		}
		return res, err
	}
	if res.Total() > 0 && s.tracker != nil {
		s.tracker.Log(fmt.Sprintf("cleanup: removed %d items, freed %.1f MB",
			res.Total(), float64(res.BytesFreed)/(1024*1024)))
	}
	s.q.Reconcile(func(id string) bool {
		_, err := s.st.GetUpload(id)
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
	return withCORS(mux)
}

func withCORS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only public, non-destructive API calls need cross-origin access.
		if r.Method != http.MethodDelete && r.URL.Path != "/api/admin/uploads" {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		// Cross-origin pages must not be allowed to cancel queues or destroy
		// uploads. Same-origin DELETE requests remain available.
		if r.Method == http.MethodDelete && !sameOrigin(r) {
			jsonErr(w, "forbidden", "cross-origin delete not allowed", http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type,X-Checksum,X-Part-Encoding,X-Transfer-Accept-Compressed,X-Upload-Ticket,X-Transfer-Retry,Range,If-Range")
		w.Header().Set("Access-Control-Expose-Headers", "ETag,Content-Range,Accept-Ranges")
		if r.Method == http.MethodOptions {
			if strings.EqualFold(r.Header.Get("Access-Control-Request-Method"), http.MethodDelete) {
				w.Header().Del("Access-Control-Allow-Origin")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(204)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // CLI clients have no Origin; the upload ID remains the capability.
	}
	u, err := url.Parse(origin)
	// Reject cross-origin requests before they reach a destructive handler.
	// A reverse proxy must forward the public Host header (see DEPLOY.md).
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		u.Host != "" && u.Host == r.Host && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == ""
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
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
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
	data, err := fs.ReadFile(s.web, "web/d.html")
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.injectVersion(data))
}

// --- uploads ---

type createUploadReq struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	MIME       string `json:"mime"`
	ExpiryDays int    `json:"expiryDays"`
	Files      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		MIME string `json:"mime"`
	} `json:"files"`
}

func (s *Server) handleUploads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.createUpload(w, r)
	case http.MethodGet:
		// list not needed
		http.Error(w, "not found", 404)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) createUpload(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.rl.allow(ip) {
		if s.tracker != nil {
			s.tracker.Log("rate limited")
		}
		jsonErr(w, "rate_limited", "too many uploads, try later", 429)
		return
	}
	var req createUploadReq
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonErr(w, "bad_request", "invalid json", 400)
		return
	}
	// single-file enforcement
	name, size, mime := req.Name, req.Size, req.MIME
	if len(req.Files) > 0 {
		if len(req.Files) != 1 {
			jsonErr(w, "bad_request", "single file per transfer only", 400)
			return
		}
		name, size, mime = req.Files[0].Name, req.Files[0].Size, req.Files[0].MIME
	}
	if name == "" || size <= 0 {
		jsonErr(w, "bad_request", "name and size required", 400)
		return
	}
	if size > s.cfg.MaxUploadSize {
		jsonErr(w, "too_large", "file too large", 413)
		return
	}
	if !storage.ValidExpiryDays(req.ExpiryDays) {
		jsonErr(w, "bad_request", "expiryDays must be 1, 3 or 7", 400)
		return
	}
	if err := s.st.EnsureFreeSpace(size); err != nil {
		jsonErr(w, "insufficient_storage", err.Error(), 507)
		return
	}
	id := s.st.NewID()
	qs, err := s.q.AcquireUpload(id, size)
	if errors.Is(err, queue.ErrQueueFull) {
		queueFull(w)
		return
	}
	if err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	u, err := s.st.CreateUploadWithMode(id, name, size, mime, req.ExpiryDays, s.cfg.CompressionMode)
	if err != nil {
		s.q.Cancel(qs.TicketID)
		s.syncQueue()
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	if s.tracker != nil && qs.State == string(queue.StateActive) {
		s.tracker.SetUpload(name, 0, "")
		s.tracker.Log("upload started")
	}
	s.syncQueue()
	total := s.st.TotalParts(size, s.cfg.ChunkSize)
	code := 201
	if qs.State != string(queue.StateActive) {
		code = 202
	}
	writeJSON(w, code, map[string]any{
		"uploadId":        u.ID,
		"chunkSize":       s.cfg.ChunkSize,
		"totalParts":      total,
		"expiresAt":       u.ExpiresAt,
		"expiryDays":      u.ExpiryDays,
		"queue":           qs,
		"compression":     compressionOffer(u.CompressionMode),
		"compressionMode": u.CompressionMode,
	})
}

func queueFull(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	jsonErr(w, "queue_full", "queue full, try again in 30 seconds", 503)
}

func (s *Server) handleUploadByID(w http.ResponseWriter, r *http.Request) {
	// path: /api/uploads/{id} or /api/uploads/{id}/parts/{n} or /api/uploads/{id}/complete
	path := strings.TrimPrefix(r.URL.Path, "/api/uploads/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "not found", 404)
		return
	}
	id := parts[0]
	// GET status
	if len(parts) == 1 {
		if r.Method == http.MethodGet {
			s.uploadStatus(w, r, id)
			return
		}
		if r.Method == http.MethodDelete {
			s.deleteUpload(w, r, id)
			return
		}
		http.Error(w, "method not allowed", 405)
		return
	}
	if parts[1] == "parts" && len(parts) == 3 {
		if r.Method == http.MethodPut {
			s.uploadPart(w, r, id, parts[2])
			return
		}
		http.Error(w, "method not allowed", 405)
		return
	}
	if parts[1] == "complete" {
		if r.Method == http.MethodPost {
			s.completeUpload(w, r, id)
			return
		}
		http.Error(w, "method not allowed", 405)
		return
	}
	http.Error(w, "not found", 404)
}

func (s *Server) uploadStatus(w http.ResponseWriter, r *http.Request, id string) {
	u, err := s.st.GetUpload(id)
	if err != nil {
		jsonErr(w, "not_found", "upload not found", 404)
		return
	}
	if s.st.IsExpired(u) {
		s.st.DeleteUpload(id)
		s.q.CancelTransfer(id)
		s.syncQueue()
		jsonErr(w, "expired", "upload expired", 410)
		return
	}
	parts, err := s.st.ListParts(id)
	if err != nil {
		jsonErr(w, "server_error", "could not list parts", 500)
		return
	}
	received := make([]int, 0, len(parts))
	encodings := make(map[int]string, len(parts))
	for _, part := range parts {
		received = append(received, part.PartNo)
		encodings[part.PartNo] = part.Encoding
	}
	stats := compressionStats(parts)
	total := s.st.TotalParts(u.Size, s.cfg.ChunkSize)
	resp := map[string]any{
		"uploadId":         u.ID,
		"name":             u.Name,
		"size":             u.Size,
		"status":           u.Status,
		"receivedParts":    received,
		"partEncodings":    encodings,
		"compressionStats": stats,
		"compressionMode":  u.CompressionMode,
		"compression":      compressionOffer(u.CompressionMode),
		"totalParts":       total,
		"chunkSize":        s.cfg.ChunkSize,
		"expiresAt":        u.ExpiresAt,
		"expiryDays":       u.ExpiryDays,
	}
	if u.Status == "uploading" && r.URL.Query().Get("peek") != "1" {
		qs, qerr := s.q.AcquireUpload(id, u.Size)
		if errors.Is(qerr, queue.ErrQueueFull) {
			queueFull(w)
			return
		}
		if qerr != nil {
			jsonErr(w, "server_error", qerr.Error(), 500)
			return
		}
		resp["queue"] = qs
		s.syncQueue()
	}
	if stats.RawParts > 0 && stats.GzipParts > 0 {
		resp["partEncoding"] = "mixed"
	} else if len(parts) > 0 {
		resp["partEncoding"] = parts[0].Encoding
	}
	writeJSON(w, 200, resp)
}

func (s *Server) requireUploading(w http.ResponseWriter, id string) *storage.Upload {
	u, err := s.st.GetUpload(id)
	if err != nil {
		jsonErr(w, "not_found", "upload not found", 404)
		return nil
	}
	if s.st.IsExpired(u) {
		s.st.DeleteUpload(id)
		s.q.CancelTransfer(id)
		s.syncQueue()
		jsonErr(w, "expired", "upload expired", 410)
		return nil
	}
	if u.Status != "uploading" {
		jsonErr(w, "bad_request", "upload not in uploading state", 409)
		return nil
	}
	return u
}

func (s *Server) admitPart(w http.ResponseWriter, id string, partNo int, encoding, expectedTicket string) (expected int64, ticket string, release func()) {
	// Completion must not release the ticket between checking the upload
	// state and acquiring its slot.
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	u := s.requireUploading(w, id)
	if u == nil {
		return
	}
	if partNo > s.st.TotalParts(u.Size, s.cfg.ChunkSize) {
		jsonErr(w, "bad_request", "part number out of range", 400)
		return
	}
	qs, qerr := s.q.AcquireUploadTicket(id, u.Size, expectedTicket)
	if errors.Is(qerr, queue.ErrNotFound) {
		jsonErr(w, "conflict", "upload ticket expired", 409)
		return
	}
	if errors.Is(qerr, queue.ErrQueueFull) {
		queueFull(w)
		return
	}
	if qerr != nil {
		jsonErr(w, "server_error", qerr.Error(), 500)
		return
	}
	if qs.State != string(queue.StateActive) {
		s.syncQueue()
		writeJSON(w, 202, map[string]any{"queue": qs})
		return
	}
	if !s.validPartEncoding(w, u, partNo, encoding) {
		return
	}
	release = s.q.BeginPart(qs.TicketID)
	if release == nil {
		w.Header().Set("Retry-After", "1")
		jsonErr(w, "busy", "too many concurrent parts", 429)
		return
	}
	s.syncQueue()
	// Mark activity before reading the body so a long part upload cannot be
	// mistaken for a stale session by the janitor.
	s.st.TouchUpload(id)
	chunk := int64(s.cfg.ChunkSize)
	return min64(chunk, u.Size-int64(partNo-1)*chunk), qs.TicketID, release
}

type timedWriter struct {
	io.Writer
	elapsed time.Duration
}

func (w *timedWriter) Write(p []byte) (int, error) {
	start := time.Now()
	n, err := w.Writer.Write(p)
	w.elapsed += time.Since(start)
	return n, err
}

type partReader struct {
	elapsed time.Duration
	io.Reader
	controller       *http.ResponseController
	limit, nextTouch time.Time
	touch            func()
}

func (p *partReader) Read(buf []byte) (int, error) {
	// A stalled read must end before the lease expires, leaving time to retry.
	deadline := time.Now().Add(35 * time.Second)
	if deadline.After(p.limit) {
		deadline = p.limit
	}
	if err := p.controller.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	start := time.Now()
	n, err := p.Reader.Read(buf)
	p.elapsed += time.Since(start)
	if n > 0 && !time.Now().Before(p.nextTouch) {
		p.touch()
		p.nextTouch = time.Now().Add(20 * time.Second)
	}
	return n, err
}

func (s *Server) uploadPart(w http.ResponseWriter, r *http.Request, id string, partStr string) {
	// Bound the time spent receiving a part, including a stalled client.
	controller := http.NewResponseController(w)
	limit := time.Now().Add(5 * time.Minute)
	if err := controller.SetReadDeadline(limit); err != nil && !errors.Is(err, http.ErrNotSupported) {
		jsonErr(w, "server_error", "could not set upload deadline", 500)
		return
	}
	if err := r.Context().Err(); err != nil {
		return
	}
	partNo, err := strconv.Atoi(partStr)
	if err != nil || partNo < 1 {
		jsonErr(w, "bad_request", "invalid part number", 400)
		return
	}
	encoding := r.Header.Get("X-Part-Encoding")
	if encoding == "" || encoding == "none" {
		encoding = storage.EncodingRaw
	}
	if encoding != storage.EncodingRaw && encoding != "gzip" {
		jsonErr(w, "bad_request", "unsupported part encoding", 400)
		return
	}
	expected, ticket, release := s.admitPart(w, id, partNo, encoding, r.Header.Get("X-Upload-Ticket"))
	if release == nil {
		return
	}
	defer release()
	// Allow deflate overhead on incompressible blocks while bounding the wire body.
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.ChunkSize)+64*1024)
	if err := s.st.EnsureFreeSpace(expected); err != nil {
		jsonErr(w, "insufficient_storage", err.Error(), 507)
		return
	}

	dir := s.st.BlobDir(id)
	tmp, err := os.CreateTemp(dir, "part-*.tmp")
	if err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := newHasher()
	buf := make([]byte, 64*1024)
	var written int64
	body := &partReader{Reader: r.Body, controller: controller, limit: limit,
		nextTouch: time.Now().Add(20 * time.Second),
		touch: func() {
			if s.q.TouchUpload(ticket) {
				s.st.TouchUpload(id)
			}
		},
	}
	readFailure := func(err error, message string) {
		tmp.Close()
		if os.IsTimeout(err) {
			s.tracker.Record(status.Metrics{UploadTimeouts: 1})
			jsonErr(w, "upload_timeout", "part read timed out", http.StatusRequestTimeout)
			return
		}
		jsonErr(w, "bad_request", message, 400)
	}
	var storedSize int64
	disk := &timedWriter{Writer: tmp}
	defer func() {
		m := status.Metrics{WriteNS: disk.elapsed.Nanoseconds(), UploadWire: storedSize, UploadOriginal: written}
		m.ReceiveNS = body.elapsed.Nanoseconds()
		if r.Header.Get("X-Transfer-Retry") == "1" {
			m.Retries++
		}
		s.tracker.Record(m)
	}()
	if encoding == "gzip" {
		// Copy the bounded encoded body first. gzip.Reader may buffer ahead,
		// so teeing it directly to disk can silently truncate gzip members.
		var copyErr error
		storedSize, copyErr = io.CopyBuffer(disk, body, buf)
		if copyErr != nil {
			readFailure(copyErr, "invalid encoded body")
			return
		}
		// Decode at most expected+1 bytes and reject trailing gzip members.
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			tmp.Close()
			jsonErr(w, "server_error", "seek failed", 500)
			return
		}
		buffered := bufio.NewReader(tmp)
		check, err := gzip.NewReader(buffered)
		if err == nil {
			check.Multistream(false)
			written, err = io.CopyBuffer(h, io.LimitReader(check, expected+1), buf)
			if closeErr := check.Close(); err == nil {
				err = closeErr
			}
		}
		if err == nil {
			if _, trailing := buffered.Peek(1); trailing != io.EOF {
				err = errors.New("trailing gzip bytes")
			}
		}
		if err != nil || written != expected {
			tmp.Close()
			jsonErr(w, "bad_request", "invalid gzip part or decoded size", 400)
			return
		}
	} else {
		for {
			n, rerr := body.Read(buf)
			if n > 0 {
				storedSize += int64(n)
				if _, werr := disk.Write(buf[:n]); werr != nil {
					tmp.Close()
					jsonErr(w, "server_error", werr.Error(), 500)
					return
				}
				h.Write(buf[:n])
				written += int64(n)
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				readFailure(rerr, rerr.Error())
				return
			}
		}
	}
	if err := tmp.Close(); err != nil {
		jsonErr(w, "server_error", "could not close part", 500)
		return
	}
	if written == 0 {
		jsonErr(w, "bad_request", "empty part", 400)
		return
	}
	if written != expected {
		jsonErr(w, "bad_request", "incorrect part size", 400)
		return
	}
	checksum := h.SumHex()
	if supplied := strings.TrimPrefix(strings.ToLower(r.Header.Get("X-Checksum")), "sha256:"); supplied != "" && supplied != checksum {
		jsonErr(w, "checksum_mismatch", "part checksum mismatch", 400)
		return
	}
	// State and encoding may have changed during the unlocked read.
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	if err := r.Context().Err(); err != nil {
		return
	}
	u := s.requireUploading(w, id)
	if u == nil {
		return
	}
	if !s.q.TouchUpload(ticket) {
		jsonErr(w, "conflict", "upload slot no longer active", 409)
		return
	}
	if !s.validPartEncoding(w, u, partNo, encoding) {
		return
	}
	// idempotency: if part exists
	if existing, err := s.st.GetPart(id, partNo); err == nil {
		if existing.Encoding != encoding {
			jsonErr(w, "bad_request", "cannot change a stored part's encoding", 400)
			return
		}
		if existing.Checksum == checksum && existing.Size == written {
			if info, statErr := os.Stat(existing.Path); statErr != nil || info.Size() != existing.StoredSize {
				jsonErr(w, "corrupt_part", "stored part missing or truncated", 409)
				return
			}
			w.WriteHeader(204)
			return
		}
		// A part already acknowledged might be in use by completion; replacing
		// it in place would invalidate the checksum. The client must start over.
		jsonErr(w, "conflict", "part already uploaded with different content", 409)
		return
	} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, sql.ErrNoRows) {
		jsonErr(w, "server_error", "could not read part metadata", 500)
		return
	}
	finalPath := filepath.Join(dir, fmt.Sprintf("part-%06d", partNo))
	if err := os.Rename(tmpName, finalPath); err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	if err := s.st.AddEncodedPart(id, partNo, written, storedSize, encoding, checksum, finalPath); err != nil {
		os.Remove(finalPath)
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	if s.tracker != nil {
		s.tracker.RecordStored(compressionStats([]storage.Part{{Encoding: encoding, Size: written, StoredSize: storedSize}}))
		receivedBytes := s.st.ReceivedBytes(id)
		s.q.UpdateUpload(id, receivedBytes)
		progress := float64(receivedBytes) / float64(u.Size)
		s.tracker.SetUpload(u.Name, progress, "")
	} else {
		s.q.UpdateUpload(id, s.st.ReceivedBytes(id))
	}
	s.syncQueue()
	w.WriteHeader(204)
}

func (s *Server) completeUpload(w http.ResponseWriter, r *http.Request, id string) {
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	u := s.requireUploading(w, id)
	if u == nil {
		return
	}
	ticket := r.Header.Get("X-Upload-Ticket")
	checkTicket := func() bool {
		if r.Context().Err() != nil {
			return false
		}
		if ticket == "" {
			return true
		}
		qs, err := s.q.AcquireUploadTicket(id, u.Size, ticket)
		if err != nil || qs.State != string(queue.StateActive) || !s.q.TouchUpload(ticket) {
			jsonErr(w, "conflict", "upload ticket expired", 409)
			return false
		}
		return true
	}
	if !checkTicket() {
		return
	}
	parts, err := s.st.ListParts(id)
	if err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	total := s.st.TotalParts(u.Size, s.cfg.ChunkSize)
	if len(parts) != total {
		jsonErr(w, "incomplete", fmt.Sprintf("expected %d parts, got %d", total, len(parts)), 400)
		return
	}
	var sum int64
	for i, p := range parts {
		if p.PartNo != i+1 || p.Size != min64(int64(s.cfg.ChunkSize), u.Size-int64(i)*int64(s.cfg.ChunkSize)) {
			jsonErr(w, "incomplete", "part order or size mismatch", 400)
			return
		}
		sum += p.Size
	}
	if sum != u.Size {
		jsonErr(w, "incomplete", "size mismatch", 400)
		return
	}
	// Verify persisted bytes against their upload-time checksums while computing
	// the full-file digest. Part hashes cannot be combined to produce SHA256(file).
	verifyStart := time.Now()
	h := newHasher()
	buf := make([]byte, 64*1024)
	for _, p := range parts {
		if !checkTicket() {
			return
		}
		f, err := os.Open(p.Path)
		if err != nil {
			jsonErr(w, "server_error", err.Error(), 500)
			return
		}
		partHash := newHasher()
		var reader io.Reader = f
		var gz *gzip.Reader
		if p.Encoding == "gzip" {
			gz, err = gzip.NewReader(f)
			if err != nil {
				f.Close()
				jsonErr(w, "corrupt_part", "invalid gzip part", 409)
				return
			}
			reader = gz
		} else if p.Encoding != storage.EncodingRaw {
			f.Close()
			jsonErr(w, "corrupt_part", "unknown part encoding", 409)
			return
		}
		n, copyErr := io.CopyBuffer(io.MultiWriter(h, partHash), reader, buf)
		if gz != nil {
			_ = gz.Close()
		}
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			jsonErr(w, "corrupt_part", "could not decode or read part", 409)
			return
		}
		if n != p.Size || p.Checksum != "" && partHash.SumHex() != p.Checksum {
			jsonErr(w, "corrupt_part", "part checksum or size mismatch", 409)
			return
		}
	}
	full := h.SumHex()
	s.tracker.Record(status.Metrics{VerifyNS: time.Since(verifyStart).Nanoseconds()})
	if !checkTicket() {
		return
	}
	if err := s.st.CompleteUpload(id, full); err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	s.q.ReleaseUpload(id)
	s.syncQueue()
	if s.tracker != nil {
		s.tracker.SetUpload(u.Name, 1, "")
		s.tracker.Log("upload done")
		go func(name string) {
			time.Sleep(3 * time.Second)
			s.tracker.ClearUploadIf(name)
		}(u.Name)
	}
	base := s.cfg.BaseURL
	if base == "" {
		proto := "http"
		if r.TLS != nil {
			proto = "https"
		}
		host := r.Host
		if s.cfg.TrustProxy {
			if r.Header.Get("X-Forwarded-Proto") == "https" {
				proto = "https"
			}
			if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
				host = forwarded
			}
		}
		base = proto + "://" + host
	}
	writeJSON(w, 200, map[string]any{
		"downloadUrl":      fmt.Sprintf("%s/d/%s", strings.TrimRight(base, "/"), id),
		"compressionStats": compressionStats(parts),
		"expiresAt":        u.ExpiresAt,
		"expiryDays":       u.ExpiryDays,
	})
}

func (s *Server) deleteUpload(w http.ResponseWriter, r *http.Request, id string) {
	if s.cfg.AdminToken != "" {
		if !s.adminAuthorized(r) {
			jsonErr(w, "unauthorized", "admin token required", 401)
			return
		}
	}
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	s.q.CancelTransfer(id)
	s.syncQueue()
	s.st.DeleteUpload(id)
	if s.tracker != nil {
		s.tracker.ClearUpload()
	}
	w.WriteHeader(204)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/downloads/")
	id = strings.TrimRight(id, "/")
	// support /info and /queue suffixes
	infoOnly := false
	queueOnly := false
	if strings.HasSuffix(id, "/info") {
		id = strings.TrimSuffix(id, "/info")
		infoOnly = true
	}
	if strings.HasSuffix(id, "/queue") {
		id = strings.TrimSuffix(id, "/queue")
		queueOnly = true
	}
	u, err := s.st.GetUpload(id)
	if err != nil {
		jsonErr(w, "not_found", "not found", 404)
		return
	}
	if s.st.IsExpired(u) {
		s.st.DeleteUpload(id)
		s.q.CancelTransfer(id)
		s.syncQueue()
		if s.tracker != nil {
			s.tracker.Log("link expired")
		}
		jsonErr(w, "expired", "expired", 410)
		return
	}
	if u.Status != "ready" {
		jsonErr(w, "not_found", "not ready", 404)
		return
	}
	etag := ""
	if len(u.Checksum) == 64 {
		etag = `"` + u.Checksum + `"`
	}
	if infoOnly {
		var hashes []string
		if r.URL.Query().Get("verify") == "1" {
			parts, err := s.st.ListParts(id)
			if err != nil {
				jsonErr(w, "server_error", "part metadata unavailable", 500)
				return
			}
			for _, p := range parts {
				hashes = append(hashes, p.Checksum)
			}
		}
		writeJSON(w, 200, map[string]any{
			"etag": etag, "chunkSize": s.cfg.ChunkSize, "partHashes": hashes,
			"id": u.ID, "name": u.Name, "size": u.Size, "mime": u.MIME,
			"expiresAt": u.ExpiresAt, "expiryDays": u.ExpiryDays,
			"downloads": u.DownloadCount, "downloadLimit": u.DownloadLimit,
		})
		return
	}
	token := r.Header.Get("X-Download-Resume")
	resume := token != "" && token != "new" && !queueOnly
	if !resume && u.DownloadLimit > 0 && u.DownloadCount >= u.DownloadLimit {
		jsonErr(w, "rate_limited", "download limit reached", 429)
		return
	}
	// Validate requests before reserving a download lane. An invalid Range or
	// invalid part metadata must not strand a queue ticket until its lease expires.
	var start, end int64
	var ranged bool
	var parts []storage.Part
	if !queueOnly {
		var valid bool
		rangeHeader := r.Header.Get("Range")
		if validator := r.Header.Get("If-Range"); validator != "" && validator != etag {
			rangeHeader = ""
		}
		start, end, ranged, valid = parseSingleRange(rangeHeader, u.Size)
		if !valid {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", u.Size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		parts, err = s.st.ListParts(id)
		if err != nil || len(parts) != s.st.TotalParts(u.Size, s.cfg.ChunkSize) {
			jsonErr(w, "server_error", "no parts", 500)
			return
		}
		var logicalSize int64
		for i, p := range parts {
			if p.PartNo != i+1 || p.Size != min64(int64(s.cfg.ChunkSize), u.Size-int64(i)*int64(s.cfg.ChunkSize)) || p.StoredSize <= 0 || p.Encoding != storage.EncodingRaw && p.Encoding != "gzip" {
				jsonErr(w, "server_error", "invalid part metadata", 500)
				return
			}
			if p.Encoding == storage.EncodingRaw && p.StoredSize != p.Size {
				jsonErr(w, "server_error", "invalid raw part size", 500)
				return
			}
			logicalSize += p.Size
		}
		if logicalSize != u.Size {
			jsonErr(w, "server_error", "part size mismatch", 500)
			return
		}
	}
	if resume && (!ranged || start <= 0 || end != u.Size-1 || etag == "" || r.Header.Get("If-Range") != etag) {
		jsonErr(w, "invalid_resume", "resume expired or invalid", 412)
		return
	}
	ticket := ""
	if !queueOnly {
		ticket = r.URL.Query().Get("ticket")
	}
	qs, qerr := s.q.AcquireDownload(ticket, id, u.Size)
	if errors.Is(qerr, queue.ErrNotFound) {
		jsonErr(w, "busy", "invalid or busy ticket", 409)
		return
	}
	if errors.Is(qerr, queue.ErrQueueFull) {
		queueFull(w)
		return
	}
	if qerr != nil {
		jsonErr(w, "server_error", qerr.Error(), 500)
		return
	}
	if queueOnly {
		s.syncQueue()
		code := 200
		if qs.State != string(queue.StateActive) {
			code = 202
		}
		writeJSON(w, code, qs)
		return
	}
	if qs.State != string(queue.StateActive) {
		s.syncQueue()
		writeJSON(w, 202, qs)
		return
	}
	key := qs.TicketID
	if !s.q.BeginDownload(key) {
		jsonErr(w, "busy", "ticket unavailable", 409)
		return
	}
	controller := http.NewResponseController(w)
	refreshDeadline := func() { _ = controller.SetWriteDeadline(time.Now().Add(60 * time.Second)) }
	refreshDeadline()
	defer controller.SetWriteDeadline(time.Time{})
	s.syncQueue()
	var qPending int64
	lastQueueReport := time.Now()
	streaming := false
	failed := false
	var metrics status.Metrics
	if r.Header.Get("X-Transfer-Retry") == "1" {
		metrics.Retries++
	}
	defer func() {
		if failed {
			metrics.Interrupted++
		}
		s.tracker.Record(metrics)
		if qPending > 0 {
			s.q.AddDownloadBytes(key, qPending)
		}
		s.q.ReleaseDownload(key)
		s.syncQueue()
	}()
	// content type
	ct := u.MIME
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Vary", "Accept-Encoding, X-Transfer-Accept-Compressed")
	w.Header().Set("Content-Disposition", attachmentDisposition(u.Name))
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if s.tracker != nil {
		s.tracker.SetDownload(u.Name, 0, "")
		s.tracker.Log("download started")
		defer func() {
			if failed || !streaming {
				s.tracker.ClearDownload()
				if failed {
					s.tracker.Log("download interrupted")
				}
				return
			}
			s.tracker.SetDownload(u.Name, 1, "")
			s.tracker.Log("download done")
			go func(name string) {
				time.Sleep(3 * time.Second)
				s.tracker.ClearDownloadIf(name)
			}(u.Name)
		}()
	}

	w.Header().Set("Accept-Ranges", "bytes")
	// Avoid a full stat pass over thousands of parts for every GET: the
	// completed upload already verified every part. Streaming failures leave
	// an incomplete response body, not a successful download.
	remainingRetries := 5
	if resume {
		remainingRetries = s.resumes.consume(token, id, etag, start)
		if remainingRetries < 0 {
			jsonErr(w, "invalid_resume", "resume invalid, expired or already used", 412)
			return
		}
	} else if err := s.st.IncrementDownload(id); err != nil {
		if errors.Is(err, storage.ErrDownloadLimit) {
			jsonErr(w, "rate_limited", "download limit reached", 429)
		} else {
			jsonErr(w, "server_error", "could not record download", 500)
		}
		return
	}
	status := 200
	if ranged {
		status = 206
	}
	length := end - start + 1
	// Browser downloads (including native navigation) must receive a stable
	// identity representation: clients may issue Range after a full response.
	// An explicit opt-in is required for the gzip wire fast path.
	allGzip := !ranged && r.Header.Get("X-Transfer-Accept-Compressed") == "gzip" && acceptsGzip(r.Header.Get("Accept-Encoding"))
	var compressedLength int64
	for _, p := range parts {
		if p.Encoding != "gzip" {
			allGzip = false
		}
		compressedLength += p.StoredSize
	}
	if allGzip {
		w.Header().Del("Accept-Ranges")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.FormatInt(compressedLength, 10))
		w.WriteHeader(200)
		streaming = true
		var sent int64
		for _, p := range parts {
			refreshDeadline()
			f, err := os.Open(p.Path)
			if err != nil {
				failed = true
				return
			}
			out := &timedWriter{Writer: w}
			n, err := io.CopyN(out, f, p.StoredSize)
			metrics.SendNS += out.elapsed.Nanoseconds()
			metrics.DownloadWire += n
			f.Close()
			if err != nil {
				failed = true
				return
			}
			sent += n
			metrics.DownloadOriginal += p.Size
			s.q.AddDownloadBytes(key, p.Size)
		}
		failed = sent != compressedLength
		return
	}
	if etag != "" {
		w.Header().Set("ETag", etag)
		if remainingRetries > 0 && (resume || token == "new" && !ranged) {
			next := rand.Text()
			w.Header().Set("X-Download-Resume", next)
			defer s.resumes.save(next, id, etag, start, remainingRetries)
		}
	}
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if status == 206 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, u.Size))
		w.WriteHeader(206)
	} else {
		w.WriteHeader(200)
	}
	streaming = true

	// stream parts
	var pos int64
	var sent int64
	lastReport := time.Now()
	buf := make([]byte, 64*1024)
	for _, p := range parts {
		partStart := pos
		partEnd := pos + p.Size - 1
		pos += p.Size
		// intersection with [start,end]
		lo := max64(partStart, start)
		hh := min64(partEnd, end)
		if lo > hh {
			continue
		}
		f, err := os.Open(p.Path)
		if err != nil {
			failed = true
			return
		}
		var reader io.Reader = f
		var gz *gzip.Reader
		if p.Encoding == "gzip" {
			gz, err = gzip.NewReader(bufio.NewReader(f))
			if err != nil {
				f.Close()
				failed = true
				return
			}
			reader = gz
		} else if p.Encoding != storage.EncodingRaw {
			f.Close()
			failed = true
			return
		}
		closePart := func() {
			if gz != nil {
				gz.Close()
			}
			f.Close()
		}
		offset := lo - partStart
		if _, err := io.CopyN(io.Discard, reader, offset); err != nil {
			closePart()
			failed = true
			return
		}
		toCopy := hh - lo + 1
		// copy toCopy bytes
		remaining := toCopy
		for remaining > 0 {
			n := int64(len(buf))
			if n > remaining {
				n = remaining
			}
			nn, err := reader.Read(buf[:n])
			if nn == 0 && err == nil {
				closePart()
				failed = true
				return
			}
			if nn > 0 {
				start := time.Now()
				nw, werr := w.Write(buf[:nn])
				metrics.SendNS += time.Since(start).Nanoseconds()
				metrics.DownloadWire += int64(nw)
				metrics.DownloadOriginal += int64(nw)
				if werr != nil || nw != nn {
					closePart()
					failed = true
					return
				}
				sent += int64(nn)
				qPending += int64(nn)
				if s.tracker != nil && time.Since(lastReport) > 250*time.Millisecond {
					s.tracker.SetDownload(u.Name, float64(sent)/float64(length), "")
					lastReport = time.Now()
				}
				if time.Since(lastQueueReport) > 250*time.Millisecond {
					refreshDeadline()
					s.q.AddDownloadBytes(key, qPending)
					qPending = 0
					lastQueueReport = time.Now()
				}
				remaining -= int64(nn)
			}
			if err != nil && remaining > 0 {
				closePart()
				failed = true
				return
			}
		}
		closePart()
	}
	failed = sent != length
}

func acceptsGzip(header string) bool {
	for _, item := range strings.Split(header, ",") {
		parts := strings.Split(strings.TrimSpace(item), ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), "gzip") {
			continue
		}
		for _, param := range parts[1:] {
			param = strings.TrimSpace(param)
			if strings.HasPrefix(param, "q=") {
				q, err := strconv.ParseFloat(strings.TrimPrefix(param, "q="), 64)
				return err == nil && q > 0 && q <= 1
			}
		}
		return true
	}
	return false
}

func attachmentDisposition(name string) string {
	// Strip controls and path separators; quote an ASCII fallback and retain
	// Unicode names through RFC 5987 filename*.
	var fallback strings.Builder
	for _, ch := range name {
		if ch < 32 || ch == 127 || ch == '/' || ch == '\\' {
			continue
		}
		if ch >= 128 {
			fallback.WriteByte('_')
		} else {
			fallback.WriteRune(ch)
		}
	}
	if fallback.Len() == 0 {
		fallback.WriteString("download")
	}
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", fallback.String(), url.PathEscape(name))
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
	if s.cfg.AdminToken != "" {
		if !s.adminAuthorized(r) {
			jsonErr(w, "unauthorized", "admin token required", 401)
			return
		}
	}
	if r.Method == http.MethodGet {
		list, err := s.st.ListUploads()
		if err != nil {
			jsonErr(w, "server_error", err.Error(), 500)
			return
		}
		writeJSON(w, 200, list)
		return
	}
	http.Error(w, "method not allowed", 405)
}

func (s *Server) adminAuthorized(r *http.Request) bool {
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
