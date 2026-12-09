package httpx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"transfer/internal/config"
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

	req1, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	req1.Header.Set("User-Agent", "client-one")
	req1.Header.Set("Range", "bytes=0-1")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp1.Body)
	resp1.Body.Close()

	req2, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	req2.Header.Set("User-Agent", "client-two")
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

	req2, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+uid, nil)
	req2.Header.Set("User-Agent", "client-two")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || !bytes.Equal(body2, data) {
		t.Fatalf("second download should be active immediately: status=%d body=%q", resp2.StatusCode, body2)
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
