package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"transfer/internal/queue"
	"transfer/internal/storage"
)

// --- download API (encrypted stream only) ---

type downloadRequest struct {
	id           string
	infoOnly     bool
	manifestOnly bool
	queueOnly    bool
}

type downloadTarget struct {
	u     *storage.Transfer
	parts []storage.Part
	etag  string
}

type downloadSpec struct {
	start  int64
	end    int64
	ranged bool
	resume bool
	token  string
}

type downloadAdmission struct {
	key              string
	remainingRetries int
}

// handleDownload is the short orchestrator: parse/validate request, load
// metadata, serve metadata-only endpoints, then admit and stream ciphertext.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	dr, ok := parseDownloadRequest(w, r)
	if !ok {
		return
	}
	target, ok := s.loadDownloadTarget(w, dr)
	if !ok {
		return
	}
	if dr.infoOnly {
		s.writeDownloadInfo(w, target)
		return
	}
	if dr.manifestOnly {
		s.writeDownloadManifest(w, r, target)
		return
	}
	if dr.queueOnly {
		s.handleDownloadQueueReservation(w, target)
		return
	}
	if r.Method == http.MethodHead {
		// A probe has no body and must never spend a download or resume token.
		setCiphertextHeaders(w, target, target.u.Size)
		w.WriteHeader(http.StatusOK)
		return
	}
	spec, ok := s.validateDownloadRequest(w, r, target)
	if !ok {
		return
	}
	admission, ok := s.admitDownload(w, r, target, spec)
	if !ok {
		return
	}
	s.streamDownload(w, r, target, spec, admission)
}

func parseDownloadRequest(w http.ResponseWriter, r *http.Request) (downloadRequest, bool) {
	id := strings.TrimPrefix(r.URL.Path, "/api/downloads/")
	id = strings.TrimRight(id, "/")
	dr := downloadRequest{}
	if strings.HasSuffix(id, "/info") {
		id = strings.TrimSuffix(id, "/info")
		dr.infoOnly = true
	}
	if strings.HasSuffix(id, "/queue") {
		id = strings.TrimSuffix(id, "/queue")
		dr.queueOnly = true
	}
	if id == "" || strings.Contains(id, "/") {
		jsonErr(w, "not_found", "not found", 404)
		return dr, false
	}
	dr.id = id
	q := r.URL.Query()
	if q.Get("info") == "1" {
		dr.infoOnly = true
	}
	dr.manifestOnly = q.Get("manifest") == "1"
	if dr.queueOnly && r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return dr, false
	}
	if dr.queueOnly && (dr.infoOnly || dr.manifestOnly) {
		jsonErr(w, "bad_request", "ambiguous queue request", http.StatusBadRequest)
		return dr, false
	}
	if !dr.queueOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", 405)
		return dr, false
	}
	return dr, true
}

func (s *Server) loadDownloadTarget(w http.ResponseWriter, dr downloadRequest) (*downloadTarget, bool) {
	u, err := s.st.GetTransfer(dr.id)
	if errors.Is(err, storage.ErrNotFound) {
		jsonErr(w, "not_found", "not found", 404)
		return nil, false
	}
	if err != nil {
		jsonErr(w, "server_error", err.Error(), 500)
		return nil, false
	}
	if s.st.IsExpired(u) {
		s.expireTransfer(dr.id, true)
		jsonErr(w, "expired", "expired", 410)
		return nil, false
	}
	if u.Status != "ready" {
		jsonErr(w, "not_found", "not ready", 404)
		return nil, false
	}
	ready, parts, verr := s.st.ValidateReady(dr.id)
	if verr != nil {
		if errors.Is(verr, storage.ErrNotFound) || errors.Is(verr, storage.ErrNotReady) {
			jsonErr(w, "not_found", "not ready", 404)
			return nil, false
		}
		if s.tracker != nil {
			s.tracker.Log("stored transfer corrupt")
		}
		jsonErr(w, "corrupt_transfer", "stored transfer is incomplete or corrupt", 500)
		return nil, false
	}
	return &downloadTarget{u: ready, parts: parts, etag: quoteETag(ready.ETag)}, true
}

func (s *Server) writeDownloadInfo(w http.ResponseWriter, target *downloadTarget) {
	u := target.u
	writeJSON(w, 200, map[string]any{
		"version":       storage.E2EEVersion,
		"id":            u.ID,
		"count":         u.Count,
		"size":          u.Size,
		"etag":          target.etag,
		"expiresAt":     u.ExpiresAt,
		"expiryDays":    u.ExpiryDays,
		"downloads":     u.DownloadCount,
		"downloadLimit": u.DownloadLimit,
	})
}

func (s *Server) writeDownloadManifest(w http.ResponseWriter, r *http.Request, target *downloadTarget) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(target.u.Manifest)))
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		w.Write(target.u.Manifest)
	}
}

func (s *Server) handleDownloadQueueReservation(w http.ResponseWriter, target *downloadTarget) {
	qs, qerr := s.q.AcquireDownload("", target.u.ID, target.u.Size)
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
	s.syncQueue()
	code := 200
	if qs.State != string(queue.StateActive) {
		code = 202
	}
	writeJSON(w, code, qs)
}

func (s *Server) validateDownloadRequest(w http.ResponseWriter, r *http.Request, target *downloadTarget) (downloadSpec, bool) {
	spec := downloadSpec{}
	token := r.Header.Get("X-Download-Resume")
	spec.token = token
	spec.resume = token != "" && token != "new"
	if !spec.resume && target.u.DownloadLimit > 0 && target.u.DownloadCount >= target.u.DownloadLimit {
		jsonErr(w, "rate_limited", "download limit reached", 429)
		return spec, false
	}
	rangeHeader := r.Header.Get("Range")
	if validator := r.Header.Get("If-Range"); validator != "" && validator != target.etag {
		rangeHeader = ""
	}
	start, end, ranged, valid := parseSingleRange(rangeHeader, target.u.Size)
	if !valid {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", target.u.Size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return spec, false
	}
	if spec.resume {
		if !ranged || start < 0 || end != target.u.Size-1 || target.etag == "" || r.Header.Get("If-Range") != target.etag {
			jsonErr(w, "invalid_resume", "resume expired or invalid", 412)
			return spec, false
		}
		if !s.resumes.check(token, target.u.ID, target.etag, start) {
			jsonErr(w, "invalid_resume", "resume invalid, expired or already used", 412)
			return spec, false
		}
	}
	spec.start, spec.end, spec.ranged = start, end, ranged
	return spec, true
}

func (s *Server) admitDownload(w http.ResponseWriter, r *http.Request, target *downloadTarget, spec downloadSpec) (*downloadAdmission, bool) {
	ticketParam := r.URL.Query().Get("ticket")
	qs, qerr := s.q.AcquireDownload(ticketParam, target.u.ID, target.u.Size)
	if errors.Is(qerr, queue.ErrNotFound) {
		jsonErr(w, "busy", "invalid or busy ticket", 409)
		return nil, false
	}
	if errors.Is(qerr, queue.ErrQueueFull) {
		queueFull(w)
		return nil, false
	}
	if qerr != nil {
		jsonErr(w, "server_error", qerr.Error(), 500)
		return nil, false
	}
	if qs.State != string(queue.StateActive) {
		s.syncQueue()
		writeJSON(w, 202, qs)
		return nil, false
	}
	key := qs.TicketID
	if !s.q.BeginDownload(key) {
		jsonErr(w, "busy", "ticket unavailable", 409)
		return nil, false
	}
	s.syncQueue()
	remainingRetries := 5
	if spec.resume {
		remainingRetries = s.resumes.consume(spec.token, target.u.ID, target.etag, spec.start)
		if remainingRetries < 0 {
			s.releaseDownloadSlot(key)
			jsonErr(w, "invalid_resume", "resume invalid, expired or already used", 412)
			return nil, false
		}
	} else if err := s.st.IncrementDownload(target.u.ID); err != nil {
		s.releaseDownloadSlot(key)
		if errors.Is(err, storage.ErrDownloadLimit) {
			jsonErr(w, "rate_limited", "download limit reached", 429)
		} else {
			jsonErr(w, "server_error", "could not record download", 500)
		}
		return nil, false
	}
	return &downloadAdmission{key: key, remainingRetries: remainingRetries}, true
}

func (s *Server) releaseDownloadSlot(key string) {
	s.q.ReleaseDownload(key)
	s.syncQueue()
}
