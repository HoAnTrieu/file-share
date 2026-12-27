package httpx

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"transfer/internal/queue"
	"transfer/internal/status"
	"transfer/internal/storage"
)

// --- upload API (e2ee-v1) ---

type createUploadReq struct {
	Version     string `json:"version"`
	Count       *int   `json:"count"`
	ExpiryDays  *int   `json:"expiryDays"`
	ExpiryHours *int   `json:"expiryHours"`
}

func (s *Server) handleUploads(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.createUpload(w, r)
	case http.MethodGet:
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
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req createUploadReq
	if err := dec.Decode(&req); err != nil {
		jsonErr(w, "bad_request", "invalid create request", 400)
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		jsonErr(w, "bad_request", "invalid create request", 400)
		return
	}
	if req.Version != storage.E2EEVersion {
		jsonErr(w, "bad_request", "version must be "+storage.E2EEVersion, 400)
		return
	}
	if req.Count == nil || !storage.ValidCount(*req.Count) {
		jsonErr(w, "bad_request", "count must be between 1 and 2560", 400)
		return
	}
	policy := policyFor(s.cfg)
	chunk := s.chunkSize()
	create := s.st.CreateTransferWithID
	expiry := req.ExpiryDays
	if len(policy.ExpiryHours) > 0 {
		if int64(*req.Count)*int64(chunk) > policy.MaxFileBytes {
			jsonErr(w, "bad_request", "file exceeds upload policy", 400)
			return
		}
		if req.ExpiryDays != nil || req.ExpiryHours == nil || !slices.Contains(policy.ExpiryHours, *req.ExpiryHours) {
			jsonErr(w, "bad_request", "invalid expiryHours", 400)
			return
		}
		create, expiry = s.st.CreateE2EEHours, req.ExpiryHours
	} else if req.ExpiryHours != nil || req.ExpiryDays == nil || !storage.ValidExpiryDays(*req.ExpiryDays) {
		jsonErr(w, "bad_request", "expiryDays must be 1, 3 or 7", 400)
		return
	}
	logicalTotal := int64(*req.Count) * int64(chunk)
	if err := s.st.EnsureFreeSpace(logicalTotal); err != nil {
		insufficientStorage(w)
		return
	}
	id := s.st.NewID()
	qs, err := s.q.AcquireUpload(id, logicalTotal)
	if errors.Is(err, queue.ErrQueueFull) {
		queueFull(w)
		return
	}
	if err != nil {
		serverError(w)
		return
	}
	u, token, err := create(id, *req.Count, *expiry, s.cfg.CompressionMode)
	if err != nil {
		s.q.Cancel(qs.TicketID)
		s.syncQueue()
		serverError(w)
		return
	}
	if s.tracker != nil && qs.State == string(queue.StateActive) {
		s.tracker.SetUpload("encrypted transfer", 0, "")
		s.tracker.Log("upload started")
	}
	s.syncQueue()
	code := 201
	if qs.State != string(queue.StateActive) {
		code = 202
	}
	writeJSON(w, code, map[string]any{
		"uploadId":        u.ID,
		"writeToken":      token,
		"compressionMode": u.CompressionMode,
		"chunkSize":       chunk,
		"totalParts":      u.Count,
		"expiresAt":       u.ExpiresAt,
		"queue":           qs,
	})
}

func queueFull(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	jsonErr(w, "queue_full", "queue full, try again in 30 seconds", 503)
}

func (s *Server) expireTransfer(id string, download bool) {
	s.st.DeleteTransfer(id)
	s.q.CancelTransfer(id)
	s.syncQueue()
	if s.tracker != nil {
		if download {
			s.tracker.Log("link expired")
		} else {
			s.tracker.Log("upload expired")
		}
	}
}

func (s *Server) loadTransferForWrite(w http.ResponseWriter, r *http.Request, id string) *storage.Transfer {
	u, err := s.st.GetTransfer(id)
	if errors.Is(err, storage.ErrNotFound) {
		jsonErr(w, "not_found", "upload not found", 404)
		return nil
	}
	if err != nil {
		serverError(w)
		return nil
	}
	if !s.st.VerifyWriteToken(u, r.Header.Get("X-Write-Token")) {
		jsonErr(w, "forbidden", "invalid write token", http.StatusForbidden)
		return nil
	}
	if s.st.IsExpired(u) {
		s.expireTransfer(id, false)
		jsonErr(w, "expired", "upload expired", 410)
		return nil
	}
	return u
}

func (s *Server) requireUploading(w http.ResponseWriter, id string) *storage.Transfer {
	u, err := s.st.GetTransfer(id)
	if errors.Is(err, storage.ErrNotFound) {
		jsonErr(w, "not_found", "upload not found", 404)
		return nil
	}
	if err != nil {
		serverError(w)
		return nil
	}
	if s.st.IsExpired(u) {
		s.expireTransfer(id, false)
		jsonErr(w, "expired", "upload expired", 410)
		return nil
	}
	if u.Status != "uploading" {
		jsonErr(w, "conflict", "upload not in uploading state", 409)
		return nil
	}
	return u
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
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			s.uploadStatus(w, r, id)
		case http.MethodDelete:
			s.deleteUpload(w, r, id)
		default:
			http.Error(w, "method not allowed", 405)
		}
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
	if parts[1] == "complete" && len(parts) == 2 {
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
	u := s.loadTransferForWrite(w, r, id)
	if u == nil {
		return
	}
	parts, err := s.st.ListParts(id)
	if err != nil {
		serverError(w)
		return
	}
	partList := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		partList = append(partList, map[string]any{
			"partNo":     p.PartNo,
			"storedSize": p.StoredSize,
			"sha256":     p.SHA256,
		})
	}
	resp := map[string]any{
		"uploadId":        u.ID,
		"status":          u.Status,
		"totalParts":      u.Count,
		"compressionMode": u.CompressionMode,
		"expiresAt":       u.ExpiresAt,
		"parts":           partList,
	}
	if u.Status == "ready" && len(u.ETag) == 64 {
		resp["etag"] = quoteETag(u.ETag)
	}
	if u.Status == "uploading" && r.URL.Query().Get("peek") != "1" {
		qs, qerr := s.q.AcquireUploadTicket(id, s.logicalTotal(u.Count), "")
		if errors.Is(qerr, queue.ErrQueueFull) {
			queueFull(w)
			return
		}
		if qerr != nil {
			serverError(w)
			return
		}
		resp["queue"] = qs
		s.syncQueue()
	}
	writeJSON(w, 200, resp)
}

func (s *Server) admitPart(w http.ResponseWriter, r *http.Request, id string, partNo int, expectedTicket string) (ticket string, release func()) {
	// Completion must not release the ticket between checking the upload
	// state and acquiring its slot.
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	u := s.requireUploading(w, id)
	if u == nil {
		return "", nil
	}
	if partNo < 1 || partNo > u.Count {
		jsonErr(w, "bad_request", "part number out of range", 400)
		return "", nil
	}
	qs, qerr := s.q.AcquireUploadTicket(id, s.logicalTotal(u.Count), expectedTicket)
	if errors.Is(qerr, queue.ErrNotFound) {
		jsonErr(w, "upload_ticket_expired", "upload ticket expired", 409)
		return "", nil
	}
	if errors.Is(qerr, queue.ErrQueueFull) {
		queueFull(w)
		return "", nil
	}
	if qerr != nil {
		serverError(w)
		return "", nil
	}
	if qs.State != string(queue.StateActive) {
		s.syncQueue()
		writeJSON(w, 202, map[string]any{"queue": qs})
		return "", nil
	}
	release = s.q.BeginPart(qs.TicketID)
	if release == nil {
		w.Header().Set("Retry-After", "1")
		jsonErr(w, "busy", "too many concurrent parts", 429)
		return "", nil
	}
	s.syncQueue()
	// Mark activity before reading the body so a long part upload cannot be
	// mistaken for a stale session by the janitor.
	if err := s.st.TouchTransfer(id); err != nil {
		slog.Debug("touch transfer failed")
	}
	return qs.TicketID, release
}

// touchUploadActivity refreshes queue activity and reports storage touch
// failures only as sanitized debug (never raw ids, tokens, paths or SQL text).
func (s *Server) touchUploadActivity(id, ticket string) {
	if s.q.TouchUpload(ticket) {
		if err := s.st.TouchTransfer(id); err != nil {
			slog.Debug("touch transfer failed")
		}
	}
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
		serverError(w)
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
	u := s.loadTransferForWrite(w, r, id)
	if u == nil {
		return
	}
	if u.Status != "uploading" {
		jsonErr(w, "conflict", "upload not in uploading state", 409)
		return
	}
	if partNo > u.Count {
		jsonErr(w, "bad_request", "part number out of range", 400)
		return
	}
	maxRecord := s.maxRecordSize()
	if r.ContentLength > maxRecord {
		jsonErr(w, "too_large", "part record too large", 413)
		return
	}
	if r.ContentLength > 0 && r.ContentLength < storage.MinRecordSize {
		jsonErr(w, "bad_request", "part record too short", 400)
		return
	}
	reserveSize := r.ContentLength
	if reserveSize <= 0 || reserveSize > maxRecord {
		reserveSize = maxRecord
	}
	releaseReserve, err := s.st.ReserveWrite(reserveSize)
	if err != nil {
		insufficientStorage(w)
		return
	}
	defer releaseReserve()

	ticket, releasePart := s.admitPart(w, r, id, partNo, r.Header.Get("X-Upload-Ticket"))
	if releasePart == nil {
		return
	}
	defer releasePart()

	tmp, tmpRel, err := s.st.CreatePartTemp(id)
	if err != nil {
		if errors.Is(err, storage.ErrCorrupt) {
			jsonErr(w, "corrupt_transfer", "unsafe storage path", 409)
			return
		}
		insufficientStorage(w)
		return
	}
	defer s.st.RemovePartTemp(tmpRel)
	r.Body = http.MaxBytesReader(w, r.Body, maxRecord)
	h := newHasher()
	buf := make([]byte, 64*1024)
	var written int64
	disk := &timedWriter{Writer: tmp}
	body := &partReader{
		Reader: r.Body, controller: controller, limit: limit,
		nextTouch: time.Now().Add(20 * time.Second),
		touch: func() {
			s.touchUploadActivity(id, ticket)
		},
	}
	defer func() {
		m := status.Metrics{
			WriteNS:    disk.elapsed.Nanoseconds(),
			ReceiveNS:  body.elapsed.Nanoseconds(),
			UploadWire: written,
		}
		if r.Header.Get("X-Transfer-Retry") == "1" {
			m.Retries++
		}
		s.tracker.Record(m)
	}()
	var readErr error
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if written+int64(n) > maxRecord {
				tmp.Close()
				jsonErr(w, "too_large", "part record too large", 413)
				return
			}
			if _, werr := disk.Write(buf[:n]); werr != nil {
				tmp.Close()
				insufficientStorage(w)
				return
			}
			h.Write(buf[:n])
			written += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			readErr = rerr
			break
		}
	}
	if readErr != nil {
		tmp.Close()
		var mbe *http.MaxBytesError
		if errors.As(readErr, &mbe) {
			jsonErr(w, "too_large", "part record too large", 413)
			return
		}
		if os.IsTimeout(readErr) || errors.Is(readErr, os.ErrDeadlineExceeded) {
			s.tracker.Record(status.Metrics{UploadTimeouts: 1})
			jsonErr(w, "upload_timeout", "part read timed out", http.StatusRequestTimeout)
			return
		}
		jsonErr(w, "bad_request", "could not read part body", 400)
		return
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		insufficientStorage(w)
		return
	}
	if err := tmp.Close(); err != nil {
		insufficientStorage(w)
		return
	}
	if written < storage.MinRecordSize {
		jsonErr(w, "bad_request", "part record too short", 400)
		return
	}
	checksum := h.SumHex()

	// Recheck state and ticket after the unlocked body read.
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	if err := r.Context().Err(); err != nil {
		return
	}
	u2 := s.requireUploading(w, id)
	if u2 == nil {
		return
	}
	if !s.q.TouchUpload(ticket) {
		jsonErr(w, "upload_ticket_expired", "upload slot no longer active", 409)
		return
	}
	if existing, err := s.st.GetPart(id, partNo); err == nil {
		if existing.StoredSize == written && existing.SHA256 == checksum {
			info, statErr := s.st.StatPart(id, partNo)
			if statErr != nil || info.Size() != existing.StoredSize {
				jsonErr(w, "corrupt_part", "stored part missing or truncated", 409)
				return
			}
			w.WriteHeader(204)
			return
		}
		jsonErr(w, "conflict", "part already uploaded with different content", 409)
		return
	} else if !errors.Is(err, storage.ErrNotFound) {
		serverError(w)
		return
	}
	finalPath := s.st.PartPath(id, partNo)
	if err := s.st.CommitPartTemp(id, tmpRel, partNo); err != nil {
		if errors.Is(err, storage.ErrCorrupt) {
			jsonErr(w, "corrupt_part", "unsafe part destination", 409)
			return
		}
		insufficientStorage(w)
		return
	}
	if err := s.st.AddPart(id, partNo, written, checksum, finalPath); err != nil {
		_ = s.st.RemovePart(id, partNo)
		serverError(w)
		return
	}
	received := s.st.StoredBytes(id)
	s.q.UpdateUpload(id, received)
	if s.tracker != nil {
		total := s.logicalTotal(u2.Count)
		progress := 0.0
		if total > 0 {
			progress = float64(received) / float64(total)
			if progress > 0.99 {
				progress = 0.99
			}
		}
		s.tracker.SetUpload("encrypted transfer", progress, "")
	}
	s.syncQueue()
	w.WriteHeader(204)
}

func (s *Server) completeUpload(w http.ResponseWriter, r *http.Request, id string) {
	u := s.loadTransferForWrite(w, r, id)
	if u == nil {
		return
	}
	if r.ContentLength > storage.MaxManifestSize {
		jsonErr(w, "too_large", "manifest exceeds 512 KiB", 413)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, storage.MaxManifestSize)
	manifest, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			jsonErr(w, "too_large", "manifest exceeds 512 KiB", 413)
			return
		}
		jsonErr(w, "bad_request", "invalid manifest body", 400)
		return
	}
	if len(manifest) == 0 {
		jsonErr(w, "bad_request", "manifest required", 400)
		return
	}
	if len(manifest) > storage.MaxManifestSize {
		jsonErr(w, "too_large", "manifest exceeds 512 KiB", 413)
		return
	}

	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	u2, err := s.st.GetTransfer(id)
	if errors.Is(err, storage.ErrNotFound) {
		jsonErr(w, "not_found", "upload not found", 404)
		return
	}
	if err != nil {
		serverError(w)
		return
	}
	if !s.st.VerifyWriteToken(u2, r.Header.Get("X-Write-Token")) {
		jsonErr(w, "forbidden", "invalid write token", http.StatusForbidden)
		return
	}
	if s.st.IsExpired(u2) {
		s.expireTransfer(id, false)
		jsonErr(w, "expired", "upload expired", 410)
		return
	}
	if u2.Status == "ready" {
		if _, _, verr := s.st.ValidateReady(id); verr != nil {
			jsonErr(w, "corrupt_transfer", "stored upload is incomplete or corrupt", 409)
			return
		}
		if u2.ManifestSize == int64(len(manifest)) && int64(len(u2.Manifest)) == u2.ManifestSize &&
			subtle.ConstantTimeCompare(u2.Manifest, manifest) == 1 {
			writeCompletion(w, u2)
			return
		}
		jsonErr(w, "conflict", "upload already completed with a different manifest", 409)
		return
	}
	if u2.Status != "uploading" {
		jsonErr(w, "conflict", "upload not in uploading state", 409)
		return
	}
	logicalTotal := s.logicalTotal(u2.Count)
	ticket := r.Header.Get("X-Upload-Ticket")
	checkTicket := func() bool {
		if r.Context().Err() != nil {
			return false
		}
		qs, qerr := s.q.AcquireUploadTicket(id, logicalTotal, ticket)
		if errors.Is(qerr, queue.ErrQueueFull) {
			queueFull(w)
			return false
		}
		if errors.Is(qerr, queue.ErrNotFound) {
			jsonErr(w, "upload_ticket_expired", "upload ticket expired", 409)
			return false
		}
		if qerr != nil {
			serverError(w)
			return false
		}
		if qs.State != string(queue.StateActive) {
			s.syncQueue()
			jsonErr(w, "upload_waiting", "upload is waiting in queue", 409)
			return false
		}
		if !s.q.TouchUpload(qs.TicketID) {
			jsonErr(w, "upload_ticket_expired", "upload ticket expired", 409)
			return false
		}
		ticket = qs.TicketID
		return true
	}
	if !checkTicket() {
		return
	}
	parts, err := s.st.ListParts(id)
	if err != nil {
		serverError(w)
		return
	}
	if len(parts) != u2.Count {
		jsonErr(w, "incomplete", fmt.Sprintf("expected %d parts, got %d", u2.Count, len(parts)), 400)
		return
	}
	verifyStart := time.Now()
	h := newHasher()
	buf := make([]byte, 64*1024)
	maxRecord := s.maxRecordSize()
	var total int64
	for i, p := range parts {
		if !checkTicket() {
			return
		}
		if p.PartNo != i+1 || p.StoredSize < storage.MinRecordSize ||
			p.StoredSize > maxRecord || len(p.SHA256) != 64 ||
			p.Path != s.st.PartPath(id, p.PartNo) {
			jsonErr(w, "corrupt_part", "invalid part metadata", 409)
			return
		}
		f, err := s.st.OpenPart(id, p.PartNo)
		if err != nil {
			jsonErr(w, "corrupt_part", "stored part missing or unsafe", 409)
			return
		}
		info, serr := f.Stat()
		if serr != nil || !info.Mode().IsRegular() || info.Size() != p.StoredSize {
			f.Close()
			jsonErr(w, "corrupt_part", "stored part size mismatch", 409)
			return
		}
		ph := newHasher()
		n, copyErr := io.CopyBuffer(io.MultiWriter(h, ph), f, buf)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil || n != p.StoredSize || ph.SumHex() != p.SHA256 {
			jsonErr(w, "corrupt_part", "part checksum or size mismatch", 409)
			return
		}
		if total > (1<<62)-n {
			jsonErr(w, "corrupt_part", "size overflow", 409)
			return
		}
		total += n
	}
	s.tracker.Record(status.Metrics{VerifyNS: time.Since(verifyStart).Nanoseconds()})
	if !checkTicket() {
		return
	}
	if s.st.IsExpired(u2) {
		s.expireTransfer(id, false)
		jsonErr(w, "expired", "upload expired", 410)
		return
	}
	etagHex := h.SumHex()
	if err := s.st.CompleteTransfer(id, manifest, total, etagHex); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			jsonErr(w, "conflict", "upload changed during completion", 409)
			return
		}
		if errors.Is(err, storage.ErrNotFound) {
			jsonErr(w, "not_found", "upload not found", 404)
			return
		}
		serverError(w)
		return
	}
	s.q.ReleaseUpload(id)
	s.syncQueue()
	if s.tracker != nil {
		s.tracker.SetUpload("encrypted transfer", 1, "")
		s.tracker.Log("upload done")
		go func() {
			time.Sleep(3 * time.Second)
			s.tracker.ClearUploadIf("encrypted transfer")
		}()
	}
	u2.ETag = etagHex
	if u2.ExpiryHours > 0 {
		ready, err := s.st.GetTransfer(id)
		if err != nil {
			serverError(w)
			return
		}
		u2 = ready
	}
	writeCompletion(w, u2)
}

func writeCompletion(w http.ResponseWriter, u *storage.Transfer) {
	out := map[string]any{"uploadId": u.ID, "etag": quoteETag(u.ETag)}
	if u.ExpiryHours > 0 {
		out["expiresAt"] = u.ExpiresAt
	}
	writeJSON(w, 200, out)
}

func (s *Server) deleteUpload(w http.ResponseWriter, r *http.Request, id string) {
	u, err := s.st.GetTransfer(id)
	if errors.Is(err, storage.ErrNotFound) {
		jsonErr(w, "not_found", "upload not found", 404)
		return
	}
	if err != nil {
		serverError(w)
		return
	}
	authorized := s.adminAuthorized(r)
	if !authorized && !s.st.VerifyWriteToken(u, r.Header.Get("X-Write-Token")) {
		jsonErr(w, "forbidden", "invalid write token", http.StatusForbidden)
		return
	}
	mu := s.partLock(id)
	mu.Lock()
	defer mu.Unlock()
	s.q.CancelTransfer(id)
	s.syncQueue()
	if err := s.st.DeleteTransfer(id); err != nil {
		serverError(w)
		return
	}
	if s.tracker != nil {
		s.tracker.ClearUpload()
	}
	w.WriteHeader(204)
}
