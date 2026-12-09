package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"transfer/internal/config"
	"transfer/internal/queue"
	"transfer/internal/status"
	"transfer/internal/storage"
)

type Server struct {
	cfg     config.Config
	st      *storage.Store
	web     fs.FS
	tracker *status.Tracker
	rl      *rateLimiter
	q       *queue.Manager
}

func New(cfg config.Config, st *storage.Store, web fs.FS, tracker *status.Tracker) *Server {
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
	return bytes.ReplaceAll(data, []byte("{{VERSION}}"), []byte(s.buildVersion()))
}

func (s *Server) syncQueue() {
	if s.tracker == nil {
		return
	}
	c := s.q.Counts()
	s.tracker.SetQueue(c.UploadActive, c.UploadWaiting, c.DownloadActive, c.DownloadWaiting)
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
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type,X-Checksum")
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		h.ServeHTTP(w, r)
	})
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
	u, err := s.st.CreateUploadWithID(id, name, size, mime, req.ExpiryDays)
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
		"uploadId":   u.ID,
		"chunkSize":  s.cfg.ChunkSize,
		"totalParts": total,
		"expiresAt":  u.ExpiresAt,
		"expiryDays": u.ExpiryDays,
		"queue":      qs,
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
	received, _ := s.st.ReceivedParts(id)
	total := s.st.TotalParts(u.Size, s.cfg.ChunkSize)
	resp := map[string]any{
		"uploadId":      u.ID,
		"name":          u.Name,
		"size":          u.Size,
		"status":        u.Status,
		"receivedParts": received,
		"totalParts":    total,
		"expiresAt":     u.ExpiresAt,
		"expiryDays":    u.ExpiryDays,
	}
	if u.Status == "uploading" {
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
	writeJSON(w, 200, resp)
}

func (s *Server) uploadPart(w http.ResponseWriter, r *http.Request, id string, partStr string) {
	partNo, err := strconv.Atoi(partStr)
	if err != nil || partNo < 1 {
		jsonErr(w, "bad_request", "invalid part number", 400)
		return
	}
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
	if u.Status != "uploading" {
		jsonErr(w, "bad_request", "upload not in uploading state", 409)
		return
	}
	qs, qerr := s.q.AcquireUpload(id, u.Size)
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
	s.q.TouchUpload(id)
	s.syncQueue()
	// Mark activity before reading the body so a long part upload cannot be
	// mistaken for a stale session by the janitor.
	s.st.TouchUpload(id)
	total := s.st.TotalParts(u.Size, s.cfg.ChunkSize)
	if partNo > total {
		jsonErr(w, "bad_request", "part number out of range", 400)
		return
	}
	// expected size for this part
	expected := int64(s.cfg.ChunkSize)
	if partNo == total {
		expected = u.Size - int64(total-1)*int64(s.cfg.ChunkSize)
		if expected <= 0 {
			expected = u.Size % int64(s.cfg.ChunkSize)
			if expected == 0 {
				expected = int64(s.cfg.ChunkSize)
			}
		}
	}
	// max body guard
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.ChunkSize)+1024)

	dir := s.st.BlobDir(id)
	tmp, err := os.CreateTemp(dir, "part-*.tmp")
	if err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	tmpName := tmp.Name()
	h := newHasher()
	buf := make([]byte, 64*1024)
	var written int64
	for {
		n, rerr := r.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				tmp.Close()
				os.Remove(tmpName)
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
			tmp.Close()
			os.Remove(tmpName)
			jsonErr(w, "bad_request", rerr.Error(), 400)
			return
		}
	}
	tmp.Close()
	if written == 0 {
		os.Remove(tmpName)
		jsonErr(w, "bad_request", "empty part", 400)
		return
	}
	if written > expected {
		os.Remove(tmpName)
		jsonErr(w, "too_large", "part too large", 413)
		return
	}
	checksum := h.SumHex()
	// idempotency: if part exists
	if existing, err := s.st.GetPart(id, partNo); err == nil {
		if existing.Checksum == checksum && existing.Size == written {
			os.Remove(tmpName)
			w.WriteHeader(204)
			return
		}
		// mismatch -> replace: delete old file
		os.Remove(existing.Path)
		s.st.Exec(`DELETE FROM parts WHERE upload_id=? AND part_no=?`, id, partNo)
	}
	finalPath := filepath.Join(dir, fmt.Sprintf("part-%06d", partNo))
	os.Rename(tmpName, finalPath)
	if err := s.st.AddPart(id, partNo, written, checksum, finalPath); err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	if s.tracker != nil {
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
		jsonErr(w, "server_error", err.Error(), 500)
		return
	}
	total := s.st.TotalParts(u.Size, s.cfg.ChunkSize)
	if len(parts) != total {
		jsonErr(w, "incomplete", fmt.Sprintf("expected %d parts, got %d", total, len(parts)), 400)
		return
	}
	var sum int64
	for _, p := range parts {
		sum += p.Size
	}
	if sum != u.Size {
		jsonErr(w, "incomplete", "size mismatch", 400)
		return
	}
	// full checksum
	h := newHasher()
	for _, p := range parts {
		f, err := os.Open(p.Path)
		if err != nil {
			jsonErr(w, "server_error", err.Error(), 500)
			return
		}
		io.CopyBuffer(h, f, make([]byte, 64*1024))
		f.Close()
	}
	full := h.SumHex()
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
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			proto = "https"
		}
		host := r.Header.Get("X-Forwarded-Host")
		if host == "" {
			host = r.Host
		}
		base = proto + "://" + host
	}
	writeJSON(w, 200, map[string]any{
		"downloadUrl": fmt.Sprintf("%s/d/%s", strings.TrimRight(base, "/"), id),
		"expiresAt":   u.ExpiresAt,
		"expiryDays":  u.ExpiryDays,
	})
}

func (s *Server) deleteUpload(w http.ResponseWriter, r *http.Request, id string) {
	if s.cfg.AdminToken != "" {
		if r.Header.Get("Authorization") != "Bearer "+s.cfg.AdminToken {
			jsonErr(w, "unauthorized", "admin token required", 401)
			return
		}
	}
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
	if infoOnly {
		writeJSON(w, 200, map[string]any{
			"id": u.ID, "name": u.Name, "size": u.Size, "mime": u.MIME,
			"expiresAt": u.ExpiresAt, "expiryDays": u.ExpiryDays,
			"downloads": u.DownloadCount, "downloadLimit": u.DownloadLimit,
		})
		return
	}
	if u.DownloadLimit > 0 && u.DownloadCount >= u.DownloadLimit {
		jsonErr(w, "rate_limited", "download limit reached", 429)
		return
	}
	key := s.downloadKey(r, id)
	qs, qerr := s.q.AcquireDownload(key, id, u.Size)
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
	s.q.TouchDownload(key)
	s.syncQueue()
	var qPending int64
	lastQueueReport := time.Now()
	defer func() {
		if qPending > 0 {
			s.q.AddDownloadBytes(key, qPending)
		}
		s.syncQueue()
	}()
	parts, err := s.st.ListParts(id)
	if err != nil || len(parts) == 0 {
		jsonErr(w, "server_error", "no parts", 500)
		return
	}
	// content type
	ct := u.MIME
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", u.Name))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	s.st.IncrementDownload(id)
	if s.tracker != nil {
		s.tracker.SetDownload(u.Name, 0, "")
		s.tracker.Log("download started")
		defer func() {
			s.tracker.SetDownload(u.Name, 1, "")
			s.tracker.Log("download done")
			go func(name string) {
				time.Sleep(3 * time.Second)
				s.tracker.ClearDownloadIf(name)
			}(u.Name)
		}()
	}

	// range handling
	var start, end int64
	end = u.Size - 1
	status := 200
	rng := r.Header.Get("Range")
	if rng != "" {
		// bytes=start-end
		rng = strings.TrimPrefix(rng, "bytes=")
		se := strings.SplitN(rng, "-", 2)
		if len(se) == 2 {
			if se[0] != "" {
				fmt.Sscan(se[0], &start)
			}
			if se[1] != "" {
				fmt.Sscan(se[1], &end)
			}
			status = 206
		}
	}
	if end >= u.Size {
		end = u.Size - 1
	}
	if start > end || start >= u.Size {
		w.WriteHeader(416)
		return
	}
	length := end - start + 1
	fullBody := status == 200 && start == 0 && end == u.Size-1
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if status == 206 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, u.Size))
		w.WriteHeader(206)
	} else {
		w.WriteHeader(200)
	}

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
			return
		}
		offset := lo - partStart
		if _, err := f.Seek(offset, 0); err != nil {
			f.Close()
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
			nn, err := f.Read(buf[:n])
			if nn > 0 {
				if _, werr := w.Write(buf[:nn]); werr != nil {
					f.Close()
					return
				}
				sent += int64(nn)
				qPending += int64(nn)
				if s.tracker != nil && time.Since(lastReport) > 250*time.Millisecond {
					s.tracker.SetDownload(u.Name, float64(sent)/float64(length), "")
					lastReport = time.Now()
				}
				if time.Since(lastQueueReport) > 250*time.Millisecond {
					s.q.AddDownloadBytes(key, qPending)
					qPending = 0
					lastQueueReport = time.Now()
				}
				remaining -= int64(nn)
			}
			if err != nil {
				break
			}
		}
		f.Close()
	}
	// A complete, non-Range download holds no resume place: free the lane now.
	if qPending > 0 {
		s.q.AddDownloadBytes(key, qPending)
		qPending = 0
	}
	if fullBody && sent == length {
		s.q.ReleaseDownload(key)
		s.syncQueue()
	}
}

func (s *Server) downloadKey(r *http.Request, id string) string {
	ua := r.UserAgent()
	if len(ua) > 128 {
		ua = ua[:128]
	}
	return s.clientIP(r) + "|" + ua + "|" + id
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
		if r.Header.Get("Authorization") != "Bearer "+s.cfg.AdminToken {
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

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i >= 0 {
				xff = xff[:i]
			}
			if ip := strings.TrimSpace(xff); ip != "" {
				return ip
			}
		}
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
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
