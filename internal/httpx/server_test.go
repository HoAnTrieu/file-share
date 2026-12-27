package httpx

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func execFixture(t *testing.T, srv *Server, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(srv.cfg.DataDir, "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("SQL fixture: %v", err)
	}
}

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
		DataDir: dir, ChunkSize: 4 * 1024 * 1024,
		ShortExpirySeconds: 0, MaxUploads: up, MaxDownloads: down,
	}
	srv := New(cfg, st, fstest.MapFS{}, nil)
	t.Cleanup(func() { st.Close(); os.RemoveAll(dir) })
	return srv, dir
}

type testSess struct {
	id, token, ticket string
	chunk             int
}

func sessFrom(t *testing.T, out map[string]any) testSess {
	t.Helper()
	s := testSess{}
	var ok bool
	if s.id, ok = out["uploadId"].(string); !ok || s.id == "" {
		t.Fatalf("missing uploadId: %v", out)
	}
	if s.token, ok = out["writeToken"].(string); !ok || s.token == "" {
		t.Fatalf("missing writeToken: %v", out)
	}
	if q, ok := out["queue"].(map[string]any); ok {
		s.ticket, _ = q["ticketId"].(string)
	}
	if c, ok := out["chunkSize"].(float64); ok {
		s.chunk = int(c)
	}
	return s
}

func postUploadCount(t *testing.T, ts *httptest.Server, count int) (int, map[string]any) {
	t.Helper()
	body := fmt.Sprintf(`{"version":"e2ee-v1","count":%d,"expiryDays":7}`, count)
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestCreateUploadAdmissionReturns507AndReleasesQueue(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.MaxStorageBytes = 1
	srv.st.SetAdmissionConfig(1, int64(srv.chunkSize()))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	status, _ := postUploadCount(t, ts, 1)
	if status != http.StatusInsufficientStorage {
		t.Fatalf("status=%d, want 507", status)
	}
	if got := srv.q.Counts().UploadActive; got != 0 {
		t.Fatalf("active upload tickets leaked: %d", got)
	}
}

func postUpload(t *testing.T, ts *httptest.Server, _ string) (int, map[string]any) {
	t.Helper()
	return postUploadCount(t, ts, 1)
}

func putRecord(t *testing.T, base string, s testSess, n int, data []byte) int {
	t.Helper()
	req, err := http.NewRequest("PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", base, s.id, n), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Write-Token", s.token)
	req.Header.Set("X-Upload-Ticket", s.ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func completeRecord(t *testing.T, base string, s testSess, manifest []byte) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", fmt.Sprintf("%s/api/uploads/%s/complete", base, s.id), bytes.NewReader(manifest))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Write-Token", s.token)
	req.Header.Set("X-Upload-Ticket", s.ticket)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	etag, _ := out["etag"].(string)
	return resp.StatusCode, etag
}

func uploadAndComplete(t *testing.T, ts *httptest.Server, s testSess, record []byte) string {
	t.Helper()
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("put record: %d", code)
	}
	code, etag := completeRecord(t, ts.URL, s, []byte("encrypted-manifest"))
	if code != 200 || etag == "" {
		t.Fatalf("complete: %d %q", code, etag)
	}
	return etag
}

func makeRecord(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%23)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.tracker = status.New()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	data := makeRecord(5000)
	body := `{"version":"e2ee-v1","count":1,"expiryDays":7}`
	resp, err := http.Post(ts.URL+"/api/uploads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	s := sessFrom(t, out)
	if code := putRecord(t, ts.URL, s, 1, data); code != 204 {
		t.Fatalf("part status %d", code)
	}
	code, etag := completeRecord(t, ts.URL, s, []byte("encrypted-manifest-bytes"))
	if code != 200 || etag == "" {
		t.Fatalf("complete %d", code)
	}
	if etag != fmt.Sprintf(`"%x"`, sha256.Sum256(data)) {
		t.Fatalf("etag %q", etag)
	}
	r, err := http.Get(ts.URL + "/api/downloads/" + s.id)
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
	for _, want := range []string{`"UploadWire":5000`, `"DownloadWire":5000`, `"VerifyNS":`, `"WriteNS":`, `"CleanupNS":`} {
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
	s := sessFrom(t, out)
	old := s.ticket
	srv.q.Cancel(old)
	record := makeRecord(64)
	req := httptest.NewRequest("PUT", "/api/uploads/"+s.id+"/parts/1", bytes.NewReader(record))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Write-Token", s.token)
	req.Header.Set("X-Upload-Ticket", old)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 409 || srv.q.Counts().UploadActive != 0 || srv.st.StoredBytes(s.id) != 0 {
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
	_, out := postUpload(t, ts, "range.txt")
	s := sessFrom(t, out)
	uploadAndComplete(t, ts, s, data)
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
		req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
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

func TestCompleteReturnsNoServerURL(t *testing.T) {
	for _, trust := range []bool{false, true} {
		srv, _ := newTestServer(t)
		srv.cfg.TrustProxy = trust
		ts := httptest.NewServer(srv.Handler())
		_, out := postUpload(t, ts, "f.txt")
		s := sessFrom(t, out)
		if code := putRecord(t, ts.URL, s, 1, makeRecord(64)); code != 204 {
			t.Fatalf("put %d", code)
		}
		req, _ := http.NewRequest("POST", ts.URL+"/api/uploads/"+s.id+"/complete", strings.NewReader("manifest"))
		req.Header.Set("X-Write-Token", s.token)
		req.Header.Set("X-Upload-Ticket", s.ticket)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "proxy.test")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || strings.Contains(string(body), "downloadUrl") ||
			strings.Contains(string(body), "proxy.test") || strings.Contains(string(body), "http") {
			t.Fatalf("trust=%v: %d %s", trust, resp.StatusCode, body)
		}
	}
}

func TestCrossOriginDeleteCannotDestroyUpload(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "cors.txt")
	s := sessFrom(t, out)
	for _, path := range []string{"/api/uploads/" + s.id, "/api/queue/nonexistent"} {
		preflight, _ := http.NewRequest(http.MethodOptions, ts.URL+path, nil)
		preflight.Header.Set("Origin", "https://evil.example")
		preflight.Header.Set("Access-Control-Request-Method", "DELETE")
		resp, err := http.DefaultClient.Do(preflight)
		if err != nil {
			t.Fatal(err)
		}
		methods := resp.Header.Get("Access-Control-Allow-Methods")
		acao := resp.Header.Get("Access-Control-Allow-Origin")
		resp.Body.Close()
		if strings.Contains(methods, "DELETE") || resp.StatusCode != http.StatusForbidden || acao != "" {
			t.Fatalf("preflight allowed cross-origin: status=%d methods=%q origin=%q", resp.StatusCode, methods, acao)
		}
		request, _ := http.NewRequest(http.MethodDelete, ts.URL+path, nil)
		request.Header.Set("Origin", "https://evil.example")
		request.Header.Set("X-Write-Token", s.token)
		resp, err = http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("cross-origin DELETE %s: %d", path, resp.StatusCode)
		}
	}
	if _, err := srv.st.GetTransfer(s.id); err != nil {
		t.Fatalf("upload deleted by cross-origin request: %v", err)
	}
	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/uploads/"+s.id, nil)
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("X-Write-Token", s.token)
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
func pausePart(t *testing.T, srv *Server, id, token, ticket, n string, data []byte) func() int {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	req := httptest.NewRequest("PUT", "/api/uploads/"+id+"/parts/"+n, &gatedPartBody{
		Reader: bytes.NewReader(data), started: started, release: release,
	})
	req.Header.Set("X-Write-Token", token)
	if ticket != "" {
		req.Header.Set("X-Upload-Ticket", ticket)
	}
	req.ContentLength = int64(len(data))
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
	u, token, err := srv.st.CreateTransfer(3, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	first := pausePart(t, srv, u.ID, token, "", "1", bytes.Repeat([]byte("a"), 1024))
	second := pausePart(t, srv, u.ID, token, "", "2", bytes.Repeat([]byte("b"), 1024))
	third := pausePart(t, srv, u.ID, token, "", "3", bytes.Repeat([]byte("c"), 1024))
	if got := srv.q.Counts().UploadActive; got != 1 {
		t.Fatalf("three parts occupied %d upload slots", got)
	}
	if res, err := srv.RunCleanup(); err != nil || res.Total() != 0 {
		t.Fatalf("cleanup during reception: %+v, %v", res, err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/", strings.NewReader(strings.Repeat("a", 1024)))
	req.Header.Set("X-Write-Token", token)
	srv.uploadPart(w, req, u.ID, "1")
	if w.Code != 429 {
		t.Errorf("expected backpressure on excess request, got %d", w.Code)
	}
	if third() != 204 || second() != 204 || first() != 204 {
		t.Fatal("concurrent part failed")
	}
	if got := srv.st.StoredBytes(u.ID); got != 3072 {
		t.Fatalf("received %d bytes", got)
	}
}

func TestConcurrentPartPublication(t *testing.T) {
	recordA := makeRecord(1024)
	recordB := makeRecord(1024)
	for i := range recordB {
		recordB[i] ^= 0x55
	}
	changed := append([]byte(nil), recordA...)
	changed[0] ^= 0xff
	for _, tc := range []struct {
		name, part string
		body       []byte
		want       int
		wantBytes  int64
		wantFiles  int
	}{
		{"other part", "2", recordB, 204, 2048, 2},
		{"same replay", "1", recordA, 204, 1024, 1},
		{"changed content", "1", changed, 409, 1024, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t)
			u, token, err := srv.st.CreateTransfer(2, 7, "auto")
			if err != nil {
				t.Fatal(err)
			}
			late := pausePart(t, srv, u.ID, token, "", tc.part, tc.body)
			first := pausePart(t, srv, u.ID, token, "", "1", recordA)
			if got := first(); got != 204 {
				t.Fatalf("first part: %d", got)
			}
			if got := late(); got != tc.want {
				t.Fatalf("late part: %d, want %d", got, tc.want)
			}
			if got := srv.st.StoredBytes(u.ID); got != tc.wantBytes {
				t.Fatalf("published %d bytes, want %d", got, tc.wantBytes)
			}
			files, err := os.ReadDir(filepath.Dir(srv.st.PartPath(u.ID, 1)))
			if err != nil || len(files) != tc.wantFiles {
				t.Fatalf("unexpected files after publication: %v %v", files, err)
			}
		})
	}
}

func TestStalledPartRechecksUpload(t *testing.T) {
	for _, state := range []string{"complete", "deleted", "expired", "conflicting retry", "cancelled ticket"} {
		t.Run(state, func(t *testing.T) {
			srv, _ := newTestServerCaps(t, 1, 1)
			u, token, err := srv.st.CreateTransfer(1, 7, "off")
			if err != nil {
				t.Fatal(err)
			}
			record := makeRecord(64)
			changed := append([]byte(nil), record...)
			changed[0] ^= 0xff
			ticket := ""
			if state == "cancelled ticket" {
				qs, qerr := srv.q.AcquireUploadTicket(u.ID, srv.logicalTotal(u.Count), "")
				if qerr != nil {
					t.Fatal(qerr)
				}
				ticket = qs.TicketID
			}
			lateBody := record
			if state == "conflicting retry" {
				lateBody = changed
			}
			late := pausePart(t, srv, u.ID, token, ticket, "1", lateBody)
			want := 409
			switch state {
			case "complete", "conflicting retry":
				first := pausePart(t, srv, u.ID, token, ticket, "1", record)
				if got := first(); got != 204 {
					t.Fatalf("first part: %d", got)
				}
				if state == "complete" {
					creq := httptest.NewRequest("POST", "/api/uploads/"+u.ID+"/complete", strings.NewReader("manifest"))
					creq.Header.Set("X-Write-Token", token)
					cw := httptest.NewRecorder()
					srv.completeUpload(cw, creq, u.ID)
					if cw.Code != 200 {
						t.Fatalf("completion failed: %d %s", cw.Code, cw.Body)
					}
				}
			case "deleted":
				dreq := httptest.NewRequest("DELETE", "/api/uploads/"+u.ID, nil)
				dreq.Header.Set("X-Write-Token", token)
				dw := httptest.NewRecorder()
				srv.deleteUpload(dw, dreq, u.ID)
				want = 404
			case "expired":
				execFixture(t, srv, "UPDATE transfers SET expires_at=1 WHERE id=?", u.ID)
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
				if got, err := os.ReadFile(part.Path); err != nil || !bytes.Equal(got, record) {
					t.Fatalf("published bytes changed: %v", err)
				}
			} else if got := srv.st.StoredBytes(u.ID); got != 0 {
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
	u, token, err := srv.st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	put := func(body io.Reader) *deadlineRecorder {
		w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		req := httptest.NewRequest(http.MethodPut, "/", body)
		req.Header.Set("X-Write-Token", token)
		srv.uploadPart(w, req, u.ID, "1")
		return w
	}
	w := put(io.MultiReader(strings.NewReader("x"), iotest.ErrReader(os.ErrDeadlineExceeded)))
	if srv.tracker.Snapshot().Metrics.UploadTimeouts != 1 {
		t.Fatal("missing timeout counter")
	}
	if w.Code != http.StatusRequestTimeout || time.Until(w.readDeadline) > 40*time.Second || time.Until(w.readDeadline) <= 0 {
		t.Fatalf("status=%d remaining=%v", w.Code, time.Until(w.readDeadline))
	}
	if retry := put(bytes.NewReader(makeRecord(1024))); retry.Code != 204 {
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
	s := sessFrom(t, out)
	record := makeRecord(64)
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("part status %d", code)
	}
	p, err := srv.st.GetPart(s.id, 1)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), record...)
	for i := range corrupt {
		corrupt[i] ^= 0xaa
	}
	if err := os.WriteFile(p.Path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	code, _ := completeRecord(t, ts.URL, s, []byte("manifest"))
	if code != 409 {
		t.Fatalf("corrupt part accepted: %d", code)
	}
}

func TestCreateUploadBodyLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/uploads", strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7,"x":"`+strings.Repeat("a", 70<<10)+`"}`))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("oversized create body status %d", w.Code)
	}
	list, err := srv.st.ListTransferSummaries(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatal("oversized request created an upload")
	}
}

func TestInvalidRangeDoesNotTakeDownloadSlot(t *testing.T) {
	srv, _ := newTestServerCaps(t, 1, 1)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUpload(t, ts, "range-slot.txt")
	s := sessFrom(t, out)
	record := makeRecord(64)
	uploadAndComplete(t, ts, s, record)
	for i := 0; i < 5; i++ {
		req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
		req.Header.Set("Range", "bytes=oops-1")
		req.Header.Set("User-Agent", fmt.Sprintf("bad-%d", i))
		r, err := http.DefaultClient.Do(req)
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
	req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
	req.Header.Set("User-Agent", "real-client")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !bytes.Equal(body, record) {
		t.Fatalf("real download status=%d body=%q", r.StatusCode, body)
	}
}

func TestExpiryValidation(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, days := range []int{1, 3, 7} {
		body := fmt.Sprintf(`{"version":"e2ee-v1","count":1,"expiryDays":%d}`, days)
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
		delta := int64(out["expiresAt"].(float64)) - time.Now().Unix()
		want := int64(days * 24 * 3600)
		if delta < want-60 || delta > want+1 {
			t.Fatalf("days %d: expiresAt delta=%d want ~%d", days, delta, want)
		}
	}

	bad := []string{
		`{"version":"e2ee-v1","count":1,"expiryDays":0}`,
		`{"version":"e2ee-v1","count":1,"expiryDays":2}`,
		`{"version":"e2ee-v1","count":1,"expiryDays":30}`,
		`{"version":"e2ee-v1","count":1,"expiryDays":"abc"}`,
		`{"version":"e2ee-v1","count":1}`,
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
		strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7}`))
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
	s := sessFrom(t, out)
	record := bytes.Repeat([]byte("helloworld0123456789"), 4)
	uploadAndComplete(t, ts, s, record)
	url := ts.URL + "/api/downloads/" + s.id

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

	req2, _ := http.NewRequest("GET", url, nil)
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
	req, _ := http.NewRequest("GET", url+"?ticket="+a.TicketID, nil)
	req.Header.Set("Range", "bytes=5-")
	req.Header.Set("If-Range", fmt.Sprintf(`"%x"`, sha256.Sum256(record)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 206 || !bytes.Equal(body, record[5:]) || srv.q.Counts().DownloadActive != 0 {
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
	s := sessFrom(t, out)
	data := bytes.Repeat([]byte("0123456789"), 4)
	uploadAndComplete(t, ts, s, data)

	req1, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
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
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
	if resp1.Header.Get("ETag") != etag {
		t.Error("missing strong identity validator")
	}

	req2, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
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
	execFixture(t, srv, "UPDATE transfers SET download_limit=3 WHERE id=?", s.id)
	get := func(token, offset string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/downloads/"+s.id, nil)
		req.Header.Set("X-Download-Resume", token)
		if offset != "" {
			req.Header.Set("X-Transfer-Retry", "1")
			req.Header.Set("Range", "bytes="+offset+"-")
			req.Header.Set("If-Range", etag)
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
	if get("forged", "4").Code == 206 {
		t.Fatal("invalid resume bypassed quota")
	}
	resumed := get(token, "5")
	if resumed.Code != 206 || !bytes.Equal(resumed.Body.Bytes(), data[5:]) {
		t.Fatalf("valid continuation: %d", resumed.Code)
	}
	if get(token, "6").Code == 206 || get("new", "").Code != 429 {
		t.Fatal("replay bypassed quota")
	}
	u, err := srv.st.GetTransfer(s.id)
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
	s := sessFrom(t, out)
	uploadAndComplete(t, ts, s, makeRecord(64))
	parts, err := srv.st.ListParts(s.id)
	if err != nil || len(parts) != 1 {
		t.Fatalf("parts: %v %v", parts, err)
	}
	if err := os.Remove(parts[0].Path); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/api/downloads/" + s.id)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("missing blob download status: %d", resp.StatusCode)
	}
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
	_, out := postUpload(t, ts, "r.bin")
	s := sessFrom(t, out)
	record := makeRecord(3000)
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("first put: %d", code)
	}
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("idempotent reupload status %d", code)
	}
}
