package httpx

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"transfer/internal/status"
	"transfer/internal/storage"
)

type downloadStreamState struct {
	s               *Server
	key             string
	length          int64
	refreshDeadline func()
	qPending        int64
	lastReport      time.Time
	lastQueueReport time.Time
	metrics         status.Metrics
}

func (st *downloadStreamState) onBytes(sent, n int64, writeDur time.Duration) {
	st.metrics.SendNS += writeDur.Nanoseconds()
	st.metrics.DownloadWire += n
	st.qPending += n
	if st.s.tracker != nil && time.Since(st.lastReport) > 250*time.Millisecond {
		st.s.tracker.SetDownload("encrypted transfer", float64(sent)/float64(st.length), "")
		st.lastReport = time.Now()
	}
	if time.Since(st.lastQueueReport) > 250*time.Millisecond {
		st.refreshDeadline()
		st.s.q.AddDownloadBytes(st.key, st.qPending)
		st.qPending = 0
		st.lastQueueReport = time.Now()
	}
}

func setCiphertextHeaders(w http.ResponseWriter, target *downloadTarget, length int64) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", target.etag)
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
}

func (s *Server) streamDownload(w http.ResponseWriter, r *http.Request, target *downloadTarget, spec downloadSpec, admission *downloadAdmission) {
	controller := http.NewResponseController(w)
	refreshDeadline := func() { _ = controller.SetWriteDeadline(time.Now().Add(60 * time.Second)) }
	refreshDeadline()
	defer controller.SetWriteDeadline(time.Time{})

	state := &downloadStreamState{
		s: s, key: admission.key, length: spec.end - spec.start + 1,
		refreshDeadline: refreshDeadline,
		lastReport:      time.Now(), lastQueueReport: time.Now(),
	}
	if r.Header.Get("X-Transfer-Retry") == "1" {
		state.metrics.Retries++
	}
	streaming, failed := false, false
	defer func() {
		if failed {
			state.metrics.Interrupted++
		}
		s.tracker.Record(state.metrics)
		if state.qPending > 0 {
			s.q.AddDownloadBytes(state.key, state.qPending)
		}
		s.q.ReleaseDownload(state.key)
		s.syncQueue()
	}()

	setCiphertextHeaders(w, target, state.length)
	if admission.remainingRetries > 0 && (spec.resume || spec.token == "new" && !spec.ranged) {
		next := newResumeToken()
		w.Header().Set("X-Download-Resume", next)
		s.resumes.save(next, target.u.ID, target.etag, spec.start, admission.remainingRetries)
	}
	if s.tracker != nil {
		s.tracker.SetDownload("encrypted transfer", 0, "")
		s.tracker.Log("download started")
		defer func() {
			if failed || !streaming {
				s.tracker.ClearDownload()
				if failed {
					s.tracker.Log("download interrupted")
				}
				return
			}
			s.tracker.SetDownload("encrypted transfer", 1, "")
			s.tracker.Log("download done")
			go func() {
				time.Sleep(3 * time.Second)
				s.tracker.ClearDownloadIf("encrypted transfer")
			}()
		}()
	}
	statusCode := 200
	if spec.ranged {
		statusCode = 206
	}
	if spec.ranged {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", spec.start, spec.end, target.u.Size))
	}
	w.WriteHeader(statusCode)
	streaming = true
	state.lastReport = time.Now()

	sent, err := s.writeEncryptedRange(r.Context(), w, target.parts, spec.start, spec.end, state.onBytes)
	if err != nil || sent != state.length {
		failed = true
	}
}

// writeEncryptedRange copies ciphertext byte interval [start,end] from the
// ordered parts through storage.OpenPart. It checks request cancellation before
// every read/write, rejects short writes, and returns the number of bytes
// successfully written.
func (s *Server) writeEncryptedRange(ctx context.Context, w io.Writer, parts []storage.Part, start, end int64, onBytes func(sent, n int64, writeDur time.Duration)) (int64, error) {
	var pos, sent int64
	buf := make([]byte, 64*1024)
	for _, p := range parts {
		if err := ctx.Err(); err != nil {
			return sent, err
		}
		partStart := pos
		partEnd := pos + p.StoredSize - 1
		pos += p.StoredSize
		lo := max64(partStart, start)
		hi := min64(partEnd, end)
		if lo > hi {
			continue
		}
		f, err := s.st.OpenPart(p.TransferID, p.PartNo)
		if err != nil {
			return sent, err
		}
		info, serr := f.Stat()
		if serr != nil || !info.Mode().IsRegular() || info.Size() != p.StoredSize {
			f.Close()
			if serr != nil {
				return sent, serr
			}
			return sent, fmt.Errorf("part size mismatch")
		}
		if offset := lo - partStart; offset > 0 {
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				f.Close()
				return sent, err
			}
		}
		remaining := hi - lo + 1
		for remaining > 0 {
			if err := ctx.Err(); err != nil {
				f.Close()
				return sent, err
			}
			n := int64(len(buf))
			if n > remaining {
				n = remaining
			}
			nn, rerr := f.Read(buf[:n])
			if nn > 0 {
				writeStart := time.Now()
				nw, werr := w.Write(buf[:nn])
				writeDur := time.Since(writeStart)
				if werr != nil {
					f.Close()
					return sent, werr
				}
				if nw != nn {
					f.Close()
					return sent, io.ErrShortWrite
				}
				sent += int64(nn)
				remaining -= int64(nn)
				if onBytes != nil {
					onBytes(sent, int64(nn), writeDur)
				}
			}
			if remaining > 0 && (rerr != nil || nn == 0) {
				f.Close()
				if rerr == nil {
					rerr = io.ErrUnexpectedEOF
				}
				return sent, rerr
			}
		}
		if err := f.Close(); err != nil {
			return sent, err
		}
	}
	return sent, nil
}
