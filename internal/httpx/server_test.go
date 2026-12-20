package httpx

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"time"

	"transfer/internal/config"
	"transfer/internal/status"
	"transfer/internal/storage"
)

func newTestServer(t *testing.T) (*Server, string) {
	return newTestServerCaps(t, 4, 4)
}

func newTestServerCaps(t *testing.T, up, down int) (*Server, string) {
	t.Helper()
	dir, _ := os.MkdirTemp("", "transfer-test-*")
	st, err := storage.Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir: dir, ChunkSize: 1024, MaxUploadSize: 1 << 30,
		ShortExpirySeconds: 0, MaxUploads: up, MaxDownloads: down,
	}
	// embed FS not needed for API tests; use empty
	var web interface{ ReadFile(string) ([]byte, error) }
	_ = web
	// Server requires embed.FS; pass zero value (tests only API)
	srv := New(cfg, st, fstest.MapFS{}, nil)
	t.Cleanup(func() { st.Close(); os.RemoveAll(dir) })
	return srv, dir
}

// fstest.MapFS used above

func TestRoundTrip(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.tracker = status.New()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	data := bytes.Repeat([]byte("a"), 5000)
	// create
	body, _ := json.Marshal(map[string]any{"name": "f.bin", "size": len(data), "mime": "application/octet-stream", "expiryDays": 7})
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var sess map[string]any
	json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	uid := sess["uploadId"].(string)
	chunkSize := int(sess["chunkSize"].(float64))
	total := int(sess["totalParts"].(float64))

	// upload parts
	off := 0
	for n := 1; n <= total; n++ {
		end := off + chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[off:end]
		req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", ts.URL, uid, n), bytes.NewReader(chunk))
		req.Header.Set("Content-Type", "application/octet-stream")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 204 {
			t.Fatalf("part %d status %d", n, r.StatusCode)
		}
		off = end
	}
	// complete
	resp, err = http.Post(ts.URL+"/api/uploads/"+uid+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("complete %d", resp.StatusCode)
	}

	// download
	r, err := http.Get(ts.URL + "/api/downloads/" + uid)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	got, _ := io.ReadAll(r.Body)
	if !bytes.Equal(got, data) {
		t.Fatal("checksum/content mismatch")
	}
	if _, err := srv.RunCleanup(); err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(srv.tracker.Snapshot())
	for _, field := range []string{"ReceiveNS", "SendNS", "UploadTimeouts"} {
		if !bytes.Contains(report, []byte(`"`+field+`":`)) {
			t.Errorf("missing %s", field)
		}
	}
	for _, want := range []string{`"UploadOriginal":5000`, `"UploadWire":5000`, `"DownloadWire":5000`, `"DownloadOriginal":5000`, `"VerifyNS":`, `"WriteNS":`, `"CleanupNS":`} {
		if !bytes.Contains(report, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestCancelledUploadCannotRejoinWithOldTicket(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "cancel.bin")
	id := out["uploadId"].(string)
	old := out["queue"].(map[string]any)["ticketId"].(string)
	srv.q.Cancel(old)
	req := httptest.NewRequest("PUT", "/api/uploads/"+id+"/parts/1", strings.NewReader("helloworld"))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Ticket", old)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 409 || srv.q.Counts().UploadActive != 0 || srv.st.ReceivedBytes(id) != 0 {
		t.Fatalf("stale PUT: %d %+v", w.Code, srv.q.Counts())
	}
}

func TestSingleRangeParser(t *testing.T) {
	for _, tc := range []struct {
		value         string
		start, end    int64
		ranged, valid bool
	}{
		{"", 0, 999, false, true},
		{"bytes=0-99", 0, 99, true, true},
		{"bytes=500-", 500, 999, true, true},
		{"bytes=-500", 500, 999, true, true},
		{"bytes=-5000", 0, 999, true, true},
		{"bytes=0-0", 0, 0, true, true},
		{"bytes=900-1500", 900, 999, true, true},
		{"bytes=0-1,4-5", 0, 0, true, false},
		{"bytes=abc-10", 0, 0, true, false},
		{"bytes=800-500", 0, 0, true, false},
		{"bytes=1000-", 0, 0, true, false},
		{"bytes=-0", 0, 0, true, false},
		{"bytes=1-2junk", 0, 0, true, false},
		{"items=0-1", 0, 0, true, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			start, end, ranged, valid := parseSingleRange(tc.value, 1000)
			if start != tc.start || end != tc.end || ranged != tc.ranged || valid != tc.valid {
				t.Fatalf("got (%d,%d,%v,%v), want (%d,%d,%v,%v)", start, end, ranged, valid, tc.start, tc.end, tc.ranged, tc.valid)
			}
		})
	}
}

func TestDownloadRangeBytes(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	data := bytes.Repeat([]byte("0123456789"), 250)
	create, _ := json.Marshal(map[string]any{"name": "range.txt", "size": len(data), "mime": "text/plain", "expiryDays": 7})
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader(create))
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		UploadID string `json:"uploadId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for n, off := 1, 0; off < len(data); n, off = n+1, off+1024 {
		end := off + 1024
		if end > len(data) {
			end = len(data)
		}
		req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", ts.URL, session.UploadID, n), bytes.NewReader(data[off:end]))
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 204 {
			t.Fatalf("part %d: %d", n, r.StatusCode)
		}
	}
	resp, err = http.Post(ts.URL+"/api/uploads/"+session.UploadID+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("complete: %d", resp.StatusCode)
	}
	for _, tc := range []struct {
		hdr          string
		code         int
		want         []byte
		contentRange string
	}{
		{"bytes=0-99", 206, data[:100], "bytes 0-99/2500"},
		{"bytes=500-", 206, data[500:], "bytes 500-2499/2500"},
		{"bytes=-500", 206, data[2000:], "bytes 2000-2499/2500"},
		{"bytes=0-0", 206, data[:1], "bytes 0-0/2500"},
		{"bytes=0-1,4-5", 416, nil, "bytes */2500"},
		{"bytes=abc-10", 416, nil, "bytes */2500"},
		{"bytes=900-800", 416, nil, "bytes */2500"},
	} {
		req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+session.UploadID, nil)
		req.Header.Set("Range", tc.hdr)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != tc.code || r.Header.Get("Content-Range") != tc.contentRange || tc.code == 206 && !bytes.Equal(got, tc.want) {
			t.Fatalf("%s: status=%d content-range=%q body=%q", tc.hdr, r.StatusCode, r.Header.Get("Content-Range"), got)
		}
	}
}

func TestShareLinkProxyHeaders(t *testing.T) {
	for _, trust := range []bool{false, true} {
		srv, _ := newTestServer(t)
		srv.cfg.TrustProxy = trust
		u, err := srv.st.CreateUploadWithID(srv.st.NewID(), "f.txt", 1, "text/plain", 7)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srv.st.BlobDir(u.ID)+"/part-000001", []byte("a"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := srv.st.AddPart(u.ID, 1, 1, "", srv.st.BlobDir(u.ID)+"/part-000001"); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://transfer.test/api/uploads/"+u.ID+"/complete", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "proxy.test")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		want := "http://transfer.test/d/"
		if trust {
			want = "https://proxy.test/d/"
		}
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("trust=%v: %d %s", trust, w.Code, w.Body.String())
		}
	}
}

func TestCrossOriginDeleteCannotDestroyUpload(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, session := postUpload(t, ts, "cors.txt")
	id := session["uploadId"].(string)
	for _, path := range []string{"/api/uploads/" + id, "/api/queue/nonexistent"} {
		preflight, _ := http.NewRequest(http.MethodOptions, ts.URL+path, nil)
		preflight.Header.Set("Origin", "https://evil.example")
		preflight.Header.Set("Access-Control-Request-Method", "DELETE")
		resp, err := http.DefaultClient.Do(preflight)
		if err != nil {
			t.Fatal(err)
		}
		methods := resp.Header.Get("Access-Control-Allow-Methods")
		resp.Body.Close()
		if strings.Contains(methods, "DELETE") || resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("preflight allowed DELETE: status=%d methods=%q origin=%q", resp.StatusCode, methods, resp.Header.Get("Access-Control-Allow-Origin"))
		}
		request, _ := http.NewRequest(http.MethodDelete, ts.URL+path, nil)
		request.Header.Set("Origin", "https://evil.example")
		resp, err = http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin DELETE %s: %d", path, resp.StatusCode)
		}
	}
	if _, err := srv.st.GetUpload(id); err != nil {
		t.Fatalf("upload deleted by cross-origin request: %v", err)
	}
	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/uploads/"+id, nil)
	req.Header.Set("Origin", ts.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("same-origin DELETE: %d", resp.StatusCode)
	}
}

func TestClientIPNormalizesMappedIPv4(t *testing.T) {
	srv, _ := newTestServer(t)
	r := httptest.NewRequest(http.MethodPost, "/api/uploads", nil)
	r.RemoteAddr = "[::ffff:192.0.2.5]:1234"
	if got := srv.clientIP(r); got != "192.0.2.5" {
		t.Fatalf("remote IP = %s", got)
	}
	srv.cfg.TrustProxy = true
	r.Header.Set("X-Forwarded-For", "::ffff:192.0.2.5, 10.0.0.2")
	if got := srv.clientIP(r); got != "192.0.2.5" {
		t.Fatalf("forwarded IP = %s", got)
	}
	r.Header.Set("X-Forwarded-For", "malformed")
	r.Header.Set("X-Real-IP", "192.0.2.6")
	if got := srv.clientIP(r); got != "192.0.2.6" {
		t.Fatalf("real IP = %s", got)
	}
}

type gatedPartBody struct {
	*bytes.Reader
	started chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func (b *gatedPartBody) Read(p []byte) (int, error) {
	b.once.Do(func() {
		close(b.started)
		<-b.release
	})
	return b.Reader.Read(p)
}

// Hold the request at the first body read so the test controls publication order.
func pausePart(t *testing.T, srv *Server, id, n, encoding string, data []byte) func() int {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	req := httptest.NewRequest("PUT", "/api/uploads/"+id+"/parts/"+n, &gatedPartBody{
		Reader: bytes.NewReader(data), started: started, release: release,
	})
	req.Header.Set("X-Part-Encoding", encoding)
	w := httptest.NewRecorder()
	go func() {
		defer close(done)
		srv.uploadPart(w, req, id, n)
	}()
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	select {
	case <-started:
	case <-done:
		t.Fatalf("part %s rejected before read: %d %s", n, w.Code, w.Body)
	case <-time.After(3 * time.Second):
		t.Fatalf("part %s blocked before body read", n)
	}
	return func() int {
		t.Helper()
		unblock()
		select {
		case <-done:
			return w.Code
		case <-time.After(3 * time.Second):
			t.Fatalf("part %s blocked after body read", n)
			return 0
		}
	}
}

func TestPartsOfOneUploadCanReceiveConcurrently(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	u, err := srv.st.CreateUpload("parallel.bin", 3072, "application/octet-stream", 7)
	if err != nil {
		t.Fatal(err)
	}
	first := pausePart(t, srv, u.ID, "1", "", bytes.Repeat([]byte("a"), 1024))
	second := pausePart(t, srv, u.ID, "2", "", bytes.Repeat([]byte("b"), 1024))
	third := pausePart(t, srv, u.ID, "3", "", bytes.Repeat([]byte("c"), 1024))
	if got := srv.q.Counts().UploadActive; got != 1 {
		t.Fatalf("three parts occupied %d upload slots", got)
	}
	if res, err := srv.RunCleanup(); err != nil || res.Total() != 0 {
		t.Fatalf("cleanup during reception: %+v, %v", res, err)
	}
	w := httptest.NewRecorder()
	srv.uploadPart(w, httptest.NewRequest("PUT", "/", strings.NewReader(strings.Repeat("a", 1024))), u.ID, "1")
	if w.Code != 429 {
		t.Errorf("expected backpressure on excess request, got %d", w.Code)
	}
	if third() != 204 || second() != 204 || first() != 204 {
		t.Fatal("concurrent part failed")
	}
	if got := srv.st.ReceivedBytes(u.ID); got != 3072 {
		t.Fatalf("received %d bytes", got)
	}
}

func TestDisabledGzipRejectedBeforeReadingBody(t *testing.T) {
	srv, _ := newTestServer(t)
	u, err := srv.st.CreateUpload("file.txt", 1024, "text/plain", 7)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.NewReader("should not be read")
	req := httptest.NewRequest("PUT", "/", body)
	req.Header.Set("X-Part-Encoding", "gzip")
	w := httptest.NewRecorder()
	srv.uploadPart(w, req, u.ID, "1")
	if w.Code != 400 || int64(body.Len()) != body.Size() {
		t.Fatalf("status %d, consumed %d bytes", w.Code, body.Size()-int64(body.Len()))
	}
}

func TestConcurrentPartPublication(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 1024)
	other := bytes.Repeat([]byte("b"), 1024)
	var encoded bytes.Buffer
	gz := gzip.NewWriter(&encoded)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, encoding, part string
		body                 []byte
		want                 int
	}{
		{"raw after gzip", "", "2", other, 204},
		{"changed encoding", "", "1", data, 400},
		{"same gzip retry", "gzip", "1", encoded.Bytes(), 204},
		{"different gzip part", "gzip", "2", encoded.Bytes(), 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t)
			srv.cfg.CompressionMode = "auto"
			u, err := srv.st.CreateUploadWithMode(srv.st.NewID(), "file.txt", 2048, "text/plain", 7, "auto")
			if err != nil {
				t.Fatal(err)
			}
			late := pausePart(t, srv, u.ID, tc.part, tc.encoding, tc.body)
			first := pausePart(t, srv, u.ID, "1", "gzip", encoded.Bytes())
			if got := first(); got != 204 {
				t.Fatalf("first gzip part: %d", got)
			}
			if got := late(); got != tc.want {
				t.Fatalf("late part: %d, want %d", got, tc.want)
			}
			wantBytes := int64(1024)
			if tc.want == 204 && tc.part == "2" {
				wantBytes = 2048
			}
			if got := srv.st.ReceivedBytes(u.ID); got != wantBytes {
				t.Fatalf("published %d bytes, want %d", got, wantBytes)
			}
			files, err := os.ReadDir(srv.st.BlobDir(u.ID))
			if err != nil || len(files) != int(wantBytes/1024) {
				t.Fatalf("unexpected files after publication: %v %v", files, err)
			}
		})
	}
}

func TestStalledPartRechecksUpload(t *testing.T) {
	for _, state := range []string{"complete", "deleted", "expired", "conflicting retry", "cancelled ticket"} {
		t.Run(state, func(t *testing.T) {
			srv, _ := newTestServerCaps(t, 1, 1)
			u, err := srv.st.CreateUpload("file.bin", 1024, "application/octet-stream", 7)
			if err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte("a"), 1024)
			late := pausePart(t, srv, u.ID, "1", "", data)
			w := httptest.NewRecorder()
			want := 409
			switch state {
			case "complete", "conflicting retry":
				if state == "conflicting retry" {
					data = bytes.Repeat([]byte("b"), 1024)
				}
				first := pausePart(t, srv, u.ID, "1", "", data)
				if got := first(); got != 204 {
					t.Fatalf("first part: %d", got)
				}
				if state == "complete" {
					srv.completeUpload(w, httptest.NewRequest("POST", "/", nil), u.ID)
					if w.Code != 200 {
						t.Fatalf("completion failed: %d", w.Code)
					}
				}
			case "deleted":
				srv.deleteUpload(w, httptest.NewRequest("DELETE", "/", nil), u.ID)
				want = 404
			case "expired":
				srv.st.Exec("UPDATE uploads SET expires_at=1 WHERE id=?", u.ID)
				want = 410
			case "cancelled ticket":
				srv.q.CancelTransfer(u.ID)
			}
			if got := late(); got != want {
				t.Errorf("late part: %d, want %d", got, want)
			}
			if state == "complete" || state == "conflicting retry" {
				part, err := srv.st.GetPart(u.ID, 1)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(part.Path); err != nil || !bytes.Equal(got, data) {
					t.Fatalf("published bytes changed: %v", err)
				}
			} else if got := srv.st.ReceivedBytes(u.ID); got != 0 {
				t.Errorf("published %d bytes after invalidation", got)
			}
			if state != "conflicting retry" && srv.q.Counts().UploadActive != 0 {
				t.Error("upload slot still active")
			}
		})
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadline time.Time
}

func (w *deadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.readDeadline = deadline
	return nil
}

func TestIdlePartTimeoutCanRetry(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.tracker = status.New()
	u, err := srv.st.CreateUpload("idle.bin", 1024, "application/octet-stream", 1)
	if err != nil {
		t.Fatal(err)
	}
	put := func(body io.Reader) *deadlineRecorder {
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		srv.uploadPart(w, httptest.NewRequest(http.MethodPut, "/", body), u.ID, "1")
		return w
	}
	w := put(io.MultiReader(strings.NewReader("x"), iotest.ErrReader(os.ErrDeadlineExceeded)))
	if srv.tracker.Snapshot().Metrics.UploadTimeouts != 1 {
		t.Fatal("missing timeout counter")
	}
	if w.Code != http.StatusRequestTimeout || time.Until(w.readDeadline) > 40*time.Second || time.Until(w.readDeadline) <= 0 {
		t.Fatalf("status=%d remaining=%v", w.Code, time.Until(w.readDeadline))
	}
	if retry := put(bytes.NewReader(make([]byte, 1024))); retry.Code != 204 {
		t.Fatalf("retry: %d %s", retry.Code, retry.Body)
	}
}

func TestPartUploadBoundsReadTime(t *testing.T) {
	srv, _ := newTestServer(t)
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	srv.uploadPart(w, httptest.NewRequest(http.MethodPut, "/api/uploads/missing/parts/0", nil), "missing", "0")
	if w.Code != 400 || w.readDeadline.Before(before.Add(4*time.Minute+50*time.Second)) || w.readDeadline.After(time.Now().Add(5*time.Minute)) {
		t.Fatalf("status=%d deadline=%v", w.Code, w.readDeadline)
	}
}

func TestCompleteRejectsCorruptPart(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "corrupt.txt")
	id := out["uploadId"].(string)
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+id+"/parts/1", strings.NewReader("0123456789"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("part status %d", resp.StatusCode)
	}
	p, err := srv.st.GetPart(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Path, []byte("ABCDEFGHIJ"), 0600); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Post(ts.URL+"/api/uploads/"+id+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("corrupt part accepted: %d", resp.StatusCode)
	}
}

func TestPartChecksumMismatch(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "check.txt")
	id := out["uploadId"].(string)
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+id+"/parts/1", strings.NewReader("0123456789"))
	req.Header.Set("X-Checksum", "sha256:"+strings.Repeat("0", 64))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("checksum mismatch: %d", resp.StatusCode)
	}
	parts, err := srv.st.ListParts(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 0 {
		t.Fatal("bad part persisted")
	}
}

func TestCreateUploadBodyLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", strings.NewReader(`{"name":"`+strings.Repeat("a", 70<<10)+`","size":10,"expiryDays":7}`))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("oversized create body status %d", w.Code)
	}
	list, err := srv.st.ListUploads()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatal("oversized request created an upload")
	}
}

func TestGzipUploadDownloadAndRanges(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	data := bytes.Repeat([]byte("hello compression 0123456789\n"), 100)
	create, _ := json.Marshal(map[string]any{"name": "text.txt", "size": len(data), "mime": "text/plain", "expiryDays": 7})
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader(create))
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		UploadID, Compression string
		ChunkSize             int
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if session.Compression != "gzip" {
		t.Fatalf("offer %q", session.Compression)
	}
	for off, n := 0, 1; off < len(data); off, n = off+session.ChunkSize, n+1 {
		end := off + session.ChunkSize
		if end > len(data) {
			end = len(data)
		}
		var encoded bytes.Buffer
		gz := gzip.NewWriter(&encoded)
		if _, err := gz.Write(data[off:end]); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", ts.URL, session.UploadID, n), &encoded)
		req.Header.Set("X-Part-Encoding", "gzip")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 204 {
			t.Fatalf("part %d: %d", n, r.StatusCode)
		}
	}
	resp, err = http.Post(ts.URL+"/api/uploads/"+session.UploadID+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("complete %d", resp.StatusCode)
	}
	u, err := srv.st.GetUpload(session.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Checksum != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("full checksum mismatch")
	}
	for _, tc := range []struct {
		name, rangeHdr, accept string
		want                   []byte
		code                   int
		enc                    string
	}{
		{"gzip", "", "gzip", data, 200, "gzip"},
		{"raw", "", "identity", data, 200, ""},
		{"range", "bytes=200-1599", "gzip", data[200:1600], 206, ""},
		{"suffix", "bytes=-1024", "gzip", data[len(data)-1024:], 206, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+session.UploadID, nil)
			req.Header.Set("Accept-Encoding", tc.accept)
			if tc.enc == "gzip" {
				req.Header.Set("X-Transfer-Accept-Compressed", "gzip")
			}
			if tc.rangeHdr != "" {
				req.Header.Set("Range", tc.rangeHdr)
			}
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if r.StatusCode != tc.code || r.Header.Get("Content-Encoding") != tc.enc {
				t.Fatalf("status %d encoding %q", r.StatusCode, r.Header.Get("Content-Encoding"))
			}
			if tc.enc == "gzip" {
				if r.Header.Get("Accept-Ranges") != "" {
					t.Fatal("gzip advertised ranges")
				}
				gz, err := gzip.NewReader(bytes.NewReader(got))
				if err != nil {
					t.Fatal(err)
				}
				got, err = io.ReadAll(gz)
				gz.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("%s returned wrong bytes", tc.name)
			}
		})
	}
}

func TestGzipValidationAndImmutablePart(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "uniform.txt")
	id := out["uploadId"].(string)
	put := func(n int, body []byte, encoding string) int {
		t.Helper()
		req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", ts.URL, id, n), bytes.NewReader(body))
		if encoding != "" {
			req.Header.Set("X-Part-Encoding", encoding)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if got := put(1, []byte("not gzip"), "gzip"); got != 400 {
		t.Fatalf("bad gzip: %d", got)
	}
	data := []byte("0123456789")
	var encoded bytes.Buffer
	gz := gzip.NewWriter(&encoded)
	gz.Write(data)
	gz.Close()
	if got := put(1, encoded.Bytes(), "gzip"); got != 204 {
		t.Fatalf("gzip part: %d", got)
	}
	if got := put(1, data, ""); got != 400 {
		t.Fatalf("mixed raw part: %d", got)
	}
	if got := put(1, append(append([]byte{}, encoded.Bytes()...), []byte("trailing")...), "gzip"); got != 400 {
		t.Fatalf("trailing bytes: %d", got)
	}
	if got := put(1, encoded.Bytes(), "gzip"); got != 204 {
		t.Fatalf("idempotent gzip: %d", got)
	}
	var other bytes.Buffer
	otherGzip := gzip.NewWriter(&other)
	otherGzip.Write([]byte("ABCDEFGHIJ"))
	otherGzip.Close()
	if got := put(1, other.Bytes(), "gzip"); got != 409 {
		t.Fatalf("different acknowledged part: %d", got)
	}
	status, err := http.Get(ts.URL + "/api/uploads/" + id)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	json.NewDecoder(status.Body).Decode(&st)
	status.Body.Close()
	if st["partEncoding"] != "gzip" {
		t.Fatalf("status part encoding %v", st["partEncoding"])
	}
}

func TestAcceptsGzip(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   bool
	}{
		{"gzip", true}, {"br, gzip;q=0.5", true}, {"gzip;q=0", false},
		{"xgzip", false}, {"gzip;q=bad", false}, {"br", false},
	} {
		if got := acceptsGzip(tc.header); got != tc.want {
			t.Fatalf("%q: got %v", tc.header, got)
		}
	}
}

func TestGzipBrowserDefaultIsRaw(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "browser.txt")
	id := out["uploadId"].(string)
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	gz.Write([]byte("0123456789"))
	gz.Close()
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+id+"/parts/1", &b)
	req.Header.Set("X-Part-Encoding", "gzip")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 204 {
		t.Fatalf("part %d", r.StatusCode)
	}
	r, err = http.Post(ts.URL+"/api/uploads/"+id+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	req, _ = http.NewRequest("GET", ts.URL+"/api/downloads/"+id, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.Header.Get("Content-Encoding") != "" || r.Header.Get("Accept-Ranges") != "bytes" || string(got) != "0123456789" {
		t.Fatalf("browser response: %q %q %q", r.Header.Get("Content-Encoding"), r.Header.Get("Accept-Ranges"), got)
	}
}

func TestInvalidRangeDoesNotTakeDownloadSlot(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "range-slot.txt")
	id := out["uploadId"].(string)
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+id+"/parts/1", strings.NewReader("0123456789"))
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	r, err = http.Post(ts.URL+"/api/uploads/"+id+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	for i := 0; i < 5; i++ {
		req, _ = http.NewRequest("GET", ts.URL+"/api/downloads/"+id, nil)
		req.Header.Set("Range", "bytes=oops-1")
		req.Header.Set("User-Agent", fmt.Sprintf("bad-%d", i))
		r, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 416 {
			t.Fatalf("bad range %d: %d", i, r.StatusCode)
		}
	}
	if c := srv.q.Counts(); c.DownloadActive != 0 || c.DownloadWaiting != 0 {
		t.Fatalf("invalid requests occupied queue: %+v", c)
	}
	req, _ = http.NewRequest("GET", ts.URL+"/api/downloads/"+id, nil)
	req.Header.Set("User-Agent", "real-client")
	r, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || string(body) != "0123456789" {
		t.Fatalf("real download status=%d body=%q", r.StatusCode, body)
	}
}

func TestSingleFileEnforcement(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	body, _ := json.Marshal(map[string]any{"files": []map[string]any{{"name": "a", "size": 10, "mime": "t"}, {"name": "b", "size": 10, "mime": "t"}}, "expiryDays": 7})
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("expected 400 got %d", resp.StatusCode)
	}
}

func TestExpiryValidation(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, days := range []int{1, 3, 7} {
		body := fmt.Sprintf(`{"name":"f.bin","size":10,"mime":"text/plain","expiryDays":%d}`, days)
		resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != 201 {
			t.Fatalf("days %d: status %d (%v)", days, resp.StatusCode, out)
		}
		if int(out["expiryDays"].(float64)) != days {
			t.Fatalf("days %d: response expiryDays=%v", days, out["expiryDays"])
		}
		delta := int64(out["expiresAt"].(float64)) - time.Now().Unix()
		want := int64(days * 24 * 3600)
		if delta < want-60 || delta > want+1 {
			t.Fatalf("days %d: expiresAt delta=%d want ~%d", days, delta, want)
		}
	}

	bad := []string{
		`{"name":"f.bin","size":10,"expiryDays":0}`,
		`{"name":"f.bin","size":10,"expiryDays":2}`,
		`{"name":"f.bin","size":10,"expiryDays":30}`,
		`{"name":"f.bin","size":10,"expiryDays":"abc"}`,
		`{"name":"f.bin","size":10}`,
	}
	for _, body := range bad {
		resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("body %s: status %d, want 400", body, resp.StatusCode)
		}
	}
}

func TestHealthVersion(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.Version = "1.2.3"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out["status"] != "ok" || out["version"] != "1.2.3" {
		t.Fatalf("health: %+v", out)
	}
}

func TestVersionInjection(t *testing.T) {
	srv := &Server{cfg: config.Config{Version: "9.9.9"}}
	got := string(srv.injectVersion([]byte("TRANSFER.EXE {{VERSION}}")))
	if got != "TRANSFER.EXE 9.9.9" {
		t.Fatalf("got %q", got)
	}
}

func TestQueueStatusCountsOnly(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/queue/status")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(body)
	for _, secret := range []string{"ticketId", "uploadId", "127.0.0.1", "file"} {
		if strings.Contains(text, secret) {
			t.Fatalf("public queue status leaked %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, `"upload"`) || !strings.Contains(text, `"download"`) {
		t.Fatalf("missing lane counts: %s", text)
	}
}

func TestUploadQueueCapacityTwo(t *testing.T) {
	srv, _ := newTestServerCaps(t, 2, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code1, out1 := postUpload(t, ts, "a.bin")
	code2, out2 := postUpload(t, ts, "b.bin")
	code3, out3 := postUpload(t, ts, "c.bin")
	if code1 != 201 || code2 != 201 || code3 != 202 {
		t.Fatalf("codes: %d %d %d", code1, code2, code3)
	}
	q1 := out1["queue"].(map[string]any)
	q2 := out2["queue"].(map[string]any)
	q3 := out3["queue"].(map[string]any)
	if q1["state"] != "active" || q2["state"] != "active" {
		t.Fatalf("first two should be active: %+v %+v", q1, q2)
	}
	if q3["state"] != "waiting" || int(q3["position"].(float64)) != 3 {
		t.Fatalf("third should wait at #1: %+v", q3)
	}

	ticket := q3["ticketId"].(string)
	resp, err := http.Get(ts.URL + "/api/queue/" + ticket)
	if err != nil {
		t.Fatal(err)
	}
	var poll map[string]any
	json.NewDecoder(resp.Body).Decode(&poll)
	resp.Body.Close()
	if poll["state"] != "waiting" || int(poll["position"].(float64)) != 3 {
		t.Fatalf("ticket poll: %+v", poll)
	}
}

func TestUploadQueueFull503(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, _ := postUpload(t, ts, "active.bin")
	if code != 201 {
		t.Fatalf("active create: %d", code)
	}
	for i := 0; i < 20; i++ {
		if _, err := srv.q.AcquireUpload(fmt.Sprintf("wait-%d", i), 10); err != nil {
			t.Fatalf("wait %d: %v", i, err)
		}
	}
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json",
		strings.NewReader(`{"name":"overflow.bin","size":10,"expiryDays":7}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("status=%d, want 503", resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "30" {
		t.Fatalf("Retry-After=%q", ra)
	}
}

type heldResponse struct {
	*httptest.ResponseRecorder
	entered, resume chan struct{}
}

func (h *heldResponse) Write(p []byte) (int, error) {
	select {
	case <-h.entered:
	default:
		close(h.entered)
		<-h.resume
	}
	return h.ResponseRecorder.Write(p)
}

func TestDownloadQueueWaits(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, out := postUpload(t, ts, "d.bin")
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	uid := out["uploadId"].(string)
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+uid+"/parts/1", bytes.NewReader([]byte("helloworld")))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = http.Post(ts.URL+"/api/uploads/"+uid+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	url := ts.URL + "/api/downloads/" + uid
	req1, _ := http.NewRequest("POST", url+"/queue", nil)
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	var a struct{ TicketID string }
	if err := json.NewDecoder(resp1.Body).Decode(&a); err != nil {
		t.Fatal(err)
	}
	resp1.Body.Close()

	req2, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	var q map[string]any
	json.NewDecoder(resp2.Body).Decode(&q)
	resp2.Body.Close()
	if resp2.StatusCode != 202 || q["state"] != "waiting" || int(q["position"].(float64)) != 2 {
		t.Fatalf("second download: status=%d queue=%+v", resp2.StatusCode, q)
	}
	if !srv.q.Cancel(q["ticketId"].(string)) || srv.q.Counts().DownloadActive != 1 {
		t.Fatal("cancel B affected A")
	}
	req, _ = http.NewRequest("GET", url+"?ticket="+a.TicketID, nil)
	req.Header.Set("Range", "bytes=5-")
	req.Header.Set("If-Range", fmt.Sprintf(`"%x"`, sha256.Sum256([]byte("helloworld"))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 206 || string(body) != "world" || srv.q.Counts().DownloadActive != 0 {
		t.Fatalf("resume %d %q %+v", res.StatusCode, body, srv.q.Counts())
	}
	// Block a real handler inside Write. Both direct clients use the same
	// address, user agent and file, with no pre-reservation.
	h := srv.Handler()
	first := &heldResponse{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(first, httptest.NewRequest("GET", url, nil))
	}()
	defer func() { close(first.resume); <-done }()
	select {
	case <-first.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first download never started")
	}
	for i := 0; i < 2; i++ {
		second := httptest.NewRecorder()
		h.ServeHTTP(second, httptest.NewRequest("GET", url, nil))
		var wait struct{ TicketID string }
		if second.Code != 202 || json.Unmarshal(second.Body.Bytes(), &wait) != nil || !srv.q.Cancel(wait.TicketID) {
			t.Fatalf("concurrent GET %d: %d %s", i, second.Code, second.Body)
		}
	}
}

func TestFullDownloadReleasesSlot(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, out := postUpload(t, ts, "full.bin")
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	uid := out["uploadId"].(string)
	data := []byte("helloworld")
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+uid+"/parts/1", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = http.Post(ts.URL+"/api/uploads/"+uid+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	req1, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	req1.Header.Set("User-Agent", "client-one")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != 200 || !bytes.Equal(body1, data) {
		t.Fatalf("first download: status=%d body=%q", resp1.StatusCode, body1)
	}
	if resp1.Header.Get("ETag") != fmt.Sprintf(`"%x"`, sha256.Sum256(data)) {
		t.Error("missing strong identity validator")
	}

	req2, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	req2.Header.Set("User-Agent", "client-two")
	req2.Header.Set("Range", "bytes=5-")
	req2.Header.Set("If-Range", `"old"`)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || !bytes.Equal(body2, data) {
		t.Fatalf("second download should be active immediately: status=%d body=%q", resp2.StatusCode, body2)
	}
	srv.st.Exec("UPDATE uploads SET download_limit=3 WHERE id=?", uid)
	get := func(token, offset string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/downloads/"+uid, nil)
		req.Header.Set("X-Download-Resume", token)
		if offset != "" {
			req.Header.Set("X-Transfer-Retry", "1")
			req.Header.Set("Range", "bytes="+offset+"-")
			req.Header.Set("If-Range", resp1.Header.Get("ETag"))
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}
	original := get("new", "")
	token := original.Header().Get("X-Download-Resume")
	if original.Code != 200 || token == "" {
		t.Fatal("no resume token")
	}
	if get("forged", "4").Code == 206 || get(token, "0").Code == 206 {
		t.Fatal("invalid resume bypassed quota")
	}
	resumed := get(token, "5")
	if resumed.Code != 206 || resumed.Body.String() != "world" {
		t.Fatalf("valid continuation: %d", resumed.Code)
	}
	if get(token, "6").Code == 206 || get("new", "").Code != 429 {
		t.Fatal("replay bypassed quota")
	}
	u, err := srv.st.GetUpload(uid)
	if err != nil || u.DownloadCount != 3 {
		t.Fatal("incorrect quota accounting")
	}
}

func TestFailedDownloadDoesNotReportDoneOnDashboard(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	srv.tracker = status.New()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	code, out := postUpload(t, ts, "missing.bin")
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	uid := out["uploadId"].(string)
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+uid+"/parts/1", bytes.NewReader([]byte("helloworld")))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = http.Post(ts.URL+"/api/uploads/"+uid+"/complete", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	parts, err := srv.st.ListParts(uid)
	if err != nil || len(parts) != 1 {
		t.Fatalf("parts: %v %v", parts, err)
	}
	if err := os.Remove(parts[0].Path); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Get(ts.URL + "/api/downloads/" + uid)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	snap := srv.tracker.Snapshot()
	for _, line := range snap.LogLines {
		if line == "download done" {
			t.Fatalf("reported successful download after missing part: %+v", snap)
		}
	}
	if snap.DownloadProgress != -1 {
		t.Fatalf("failed download left progress active: %+v", snap)
	}
}

func TestQueueTicketExpired(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/queue/nope")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 410 || !strings.Contains(string(body), "expired") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
}

func postUpload(t *testing.T, ts *httptest.Server, name string) (int, map[string]any) {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"size":10,"mime":"text/plain","expiryDays":7}`, name)
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestInvalidLink404(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/downloads/doesnotexist1234567890")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("expected 404 got %d", resp.StatusCode)
	}
}

func TestResumeIdempotent(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	data := bytes.Repeat([]byte("b"), 3000)
	body, _ := json.Marshal(map[string]any{"name": "r.bin", "size": len(data), "mime": "application/octet-stream", "expiryDays": 7})
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var sess map[string]any
	json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	uid := sess["uploadId"].(string)
	chunkSize := int(sess["chunkSize"].(float64))
	// upload part1 twice
	chunk := data[:chunkSize]
	req, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+uid+"/parts/1", bytes.NewReader(chunk))
	req.Header.Set("Content-Type", "application/octet-stream")
	r1, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r1.Body.Close()
	req2, _ := http.NewRequest("PUT", ts.URL+"/api/uploads/"+uid+"/parts/1", bytes.NewReader(chunk))
	req2.Header.Set("Content-Type", "application/octet-stream")
	r2, err2 := http.DefaultClient.Do(req2)
	if err2 != nil {
		t.Fatal(err2)
	}
	r2.Body.Close()
	if r2.StatusCode != 204 {
		t.Fatalf("idempotent reupload status %d", r2.StatusCode)
	}
}
