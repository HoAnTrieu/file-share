package httpx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"transfer/internal/status"
	"transfer/internal/storage"
)

type shortResponseWriter struct {
	*httptest.ResponseRecorder
}

func (w *shortResponseWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := len(p)
	if n > 1 {
		n--
	}
	nw, err := w.ResponseRecorder.Write(p[:n])
	return nw, err
}

type shortIOWriter struct{}

func (shortIOWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

func TestDownloadProbesDoNotConsumeQuotaOrReserveSlots(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	tr, parts, first, second := writeTwoPartReady(t, srv)
	tr.ETag = fmt.Sprintf("%x", sha256.Sum256(append(first, second...)))
	if err := srv.st.CompleteTransfer(tr.ID, makeRecord(64), int64(len(first)+len(second)), tr.ETag); err != nil {
		t.Fatal(err)
	}
	path := "/api/downloads/" + tr.ID
	handler := srv.Handler()
	req := httptest.NewRequest("HEAD", path, nil)
	req.Header.Set("X-Download-Resume", "new")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("X-Download-Resume") != "" ||
		w.Header().Get("Content-Length") != fmt.Sprint(parts[0].StoredSize+parts[1].StoredSize) ||
		w.Header().Get("ETag") != quoteETag(tr.ETag) {
		t.Errorf("HEAD: status %d, %d body bytes, unexpected metadata", w.Code, w.Body.Len())
	}
	got, err := srv.st.GetTransfer(tr.ID)
	if err != nil || got.DownloadCount != 0 {
		t.Errorf("HEAD changed quota or failed: %v", err)
	}
	for _, method := range []string{"GET", "HEAD", "DELETE", "PUT"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path+"/queue", nil))
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Errorf("%s /queue: %d, want 405 Allow POST", method, w.Code)
		}
	}
	if c := srv.q.Counts(); c.DownloadActive != 0 || c.DownloadWaiting != 0 {
		t.Errorf("probes reserved download slots: %+v", c)
	}
}

func TestDownloadFailurePaths(t *testing.T) {
	record := makeRecord(2048)

	t.Run("short writer interrupts and releases queue", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		srv.tracker = status.New()
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		uploadAndComplete(t, ts, s, record)
		w := &shortResponseWriter{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
		srv.Handler().ServeHTTP(w, req)
		if c := srv.q.Counts(); c.DownloadActive != 0 || c.DownloadWaiting != 0 {
			t.Fatalf("short writer leaked queue slot: %+v", c)
		}
		snap := srv.tracker.Snapshot()
		if snap.Metrics.Interrupted != 1 {
			t.Fatalf("short writer interrupted metric=%d, want 1", snap.Metrics.Interrupted)
		}
		for _, line := range snap.LogLines {
			if line == "download done" {
				t.Fatalf("short writer reported successful download: %+v", snap)
			}
		}
	})

	t.Run("cancelled request stops before writing body and releases queue", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		srv.tracker = status.New()
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		uploadAndComplete(t, ts, s, record)
		req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
		ctx, cancel := context.WithCancel(req.Context())
		cancel()
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Body.Len() != 0 {
			t.Fatalf("cancelled request wrote %d body bytes", w.Body.Len())
		}
		if c := srv.q.Counts(); c.DownloadActive != 0 || c.DownloadWaiting != 0 {
			t.Fatalf("cancelled request leaked queue slot: %+v", c)
		}
		snap := srv.tracker.Snapshot()
		if snap.Metrics.Interrupted != 1 {
			t.Fatalf("cancelled request interrupted metric=%d, want 1", snap.Metrics.Interrupted)
		}
		for _, line := range snap.LogLines {
			if line == "download done" {
				t.Fatalf("cancelled request reported successful download: %+v", snap)
			}
		}
	})

	t.Run("queue released when quota DB update fails", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		uploadAndComplete(t, ts, s, record)
		execFixture(t, srv, `CREATE TRIGGER fail_download BEFORE UPDATE OF download_count ON transfers
			BEGIN SELECT RAISE(ABORT,'download-fail'); END;`)
		req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("quota DB failure status=%d body=%s", w.Code, w.Body)
		}
		if c := srv.q.Counts(); c.DownloadActive != 0 || c.DownloadWaiting != 0 {
			t.Fatalf("quota failure leaked queue slot: %+v", c)
		}
	})

	t.Run("queue full rejects without claiming slot", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		uploadAndComplete(t, ts, s, record)
		// Fill the download lane with one active ticket and 20 waiters.
		resp := rc5Do(t, "POST", ts.URL+"/api/downloads/"+s.id+"/queue", nil, nil)
		resp.Body.Close()
		for i := 0; i < 20; i++ {
			req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusAccepted {
				t.Fatalf("waiter %d status=%d", i, w.Code)
			}
		}
		req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("overflow status=%d body=%s", w.Code, w.Body)
		}
		c := srv.q.Counts()
		if c.DownloadActive != 1 || c.DownloadWaiting != 20 {
			t.Fatalf("overflow changed pre-existing queue counts: %+v", c)
		}
	})
}

func writeTwoPartReady(t *testing.T, srv *Server) (*storage.Transfer, []storage.Part, []byte, []byte) {
	t.Helper()
	u, _, err := srv.st.CreateTransfer(2, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	p1 := makeRecord(100)
	p2 := makeRecord(80)
	for i := range p2 {
		p2[i] ^= 0x33
	}
	for n, data := range [][]byte{p1, p2} {
		partNo := n + 1
		path := srv.st.PartPath(u.ID, partNo)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if err := srv.st.AddPart(u.ID, partNo, int64(len(data)), sum, path); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := srv.st.ListParts(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return u, parts, p1, p2
}

func TestDownloadRangeHelperFailurePaths(t *testing.T) {
	srv, _ := newTestServer(t)
	_, parts, p1, p2 := writeTwoPartReady(t, srv)

	var buf bytes.Buffer
	sent, err := srv.writeEncryptedRange(context.Background(), &buf, parts, 50, 149, nil)
	want := append(append([]byte(nil), p1[50:]...), p2[:50]...)
	if err != nil || sent != 100 || !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("cross-part range: sent=%d err=%v body=%d", sent, err, buf.Len())
	}

	_, err = srv.writeEncryptedRange(context.Background(), shortIOWriter{}, parts, 0, 179, nil)
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short writer err=%v, want io.ErrShortWrite", err)
	}

	buf.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sent, err = srv.writeEncryptedRange(ctx, &buf, parts, 0, 179, nil)
	if !errors.Is(err, context.Canceled) || sent != 0 || buf.Len() != 0 {
		t.Fatalf("cancelled range: sent=%d err=%v body=%d", sent, err, buf.Len())
	}
	// Existing Range semantics remain covered by HTTP tests; verify error does
	// not expose internal storage paths.
	if strings.Contains(err.Error(), "part-000001") {
		t.Fatalf("range error leaked path: %v", err)
	}
}
