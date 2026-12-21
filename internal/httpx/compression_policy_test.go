package httpx

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"transfer/internal/status"
)

func TestPolicyAdmission(t *testing.T) {
	for _, mode := range []string{"auto", "force", "off"} {
		srv, _ := newTestServer(t)
		srv.cfg.CompressionMode = mode
		ts := httptest.NewServer(srv.Handler())
		code, out := postUploadCount(t, ts, 1)
		ts.Close()
		if code != 201 {
			t.Fatalf("mode %s: create %d", mode, code)
		}
		if out["compressionMode"] != mode {
			t.Fatalf("mode %s: response compressionMode=%v", mode, out["compressionMode"])
		}
		// The create response never exposes a per-part compression offer or a
		// server URL; compression flags live inside the encrypted payload.
		if _, ok := out["compression"]; ok {
			t.Fatalf("mode %s: legacy compression offer exposed", mode)
		}
		if _, ok := out["downloadUrl"]; ok {
			t.Fatalf("mode %s: server URL exposed", mode)
		}
	}
}

func TestPolicyResume(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUploadCount(t, ts, 1)
	s := sessFrom(t, out)
	// Changing server config later must not alter an existing upload's policy.
	srv.cfg.CompressionMode = "force"
	if code := putRecord(t, ts.URL, s, 1, makeRecord(128)); code != 204 {
		t.Fatalf("put: %d", code)
	}
	req := httptest.NewRequest("GET", "/api/uploads/"+s.id+"?peek=1", nil)
	req.Header.Set("X-Write-Token", s.token)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	var status map[string]any
	json.Unmarshal(w.Body.Bytes(), &status)
	if w.Code != 200 || status["compressionMode"] != "auto" {
		t.Fatalf("policy changed after create: %d %v", w.Code, status)
	}
}

func TestMixedRoundTrip(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUploadCount(t, ts, 1)
	s := sessFrom(t, out)
	data := makeRecord(2048)
	uploadAndComplete(t, ts, s, data)
	req, _ := http.NewRequest("GET", ts.URL+"/api/downloads/"+s.id, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("X-Transfer-Accept-Compressed", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "" ||
		!bytes.Equal(got, data) || resp.Header.Get("ETag") == "" {
		t.Fatalf("mixed GET %d %v", resp.StatusCode, resp.Header)
	}
	req.Header.Set("If-Range", resp.Header.Get("ETag"))
	req.Header.Set("Range", "bytes=1000-1049")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !bytes.Equal(got, data[1000:1050]) {
		t.Fatalf("range %d body=%d", resp.StatusCode, len(got))
	}
}

func TestCommittedCompressionMetrics(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.CompressionMode = "auto"
	srv.tracker = status.New()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	_, out := postUploadCount(t, ts, 1)
	s := sessFrom(t, out)
	record := makeRecord(128)
	if code := putRecord(t, ts.URL, s, 1, record[:10]); code != 400 {
		t.Fatalf("short record: %d", code)
	}
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("record: %d", code)
	}
	if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
		t.Fatalf("replay: %d", code)
	}
	snap := srv.tracker.Snapshot()
	if snap.Stored.RawParts != 0 || snap.Stored.GzipParts != 0 || snap.Stored.StoredBytes != 0 {
		t.Fatalf("server claimed plaintext compression stats: %+v", snap.Stored)
	}
	if snap.Metrics.UploadWire != int64(2*len(record)) {
		t.Fatalf("upload wire bytes = %d, want %d", snap.Metrics.UploadWire, 2*len(record))
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv, _ := newTestServer(t)
	h := srv.Handler()
	for _, path := range []string{"/", "/d/abc", "/missing"} {
		req := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		csp := w.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "connect-src 'self'") ||
			!strings.Contains(csp, "worker-src 'self'") || strings.Contains(csp, "*") {
			t.Fatalf("%s CSP: %q", path, csp)
		}
		if w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("%s referrer policy: %q", path, w.Header().Get("Referrer-Policy"))
		}
	}
	// API responses never get CORS wildcard and never cache secrets.
	req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7}`))
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("cross-origin create: %d %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
	req = httptest.NewRequest("POST", "/api/uploads", strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7}`))
	req.Header.Set("Origin", "http://example.com")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("same-origin create: %d headers=%v body=%s", w.Code, w.Header(), w.Body)
	}
	if strings.Contains(w.Body.String(), `"error"`) {
		t.Fatalf("same-origin create unexpectedly failed: %s", w.Body)
	}
}
