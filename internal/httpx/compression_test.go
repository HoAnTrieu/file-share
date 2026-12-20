package httpx

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"transfer/internal/status"
)

func newSession(t *testing.T, s *Server, mime string, size int) string {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(fmt.Sprintf(`{"name":"sample","mime":%q,"expiryDays":1,"size":%d}`, mime, size)))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	var out struct{ UploadID, CompressionMode, Compression string }
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.UploadID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if out.CompressionMode != s.cfg.CompressionMode || (out.Compression == "gzip") != (s.cfg.CompressionMode != "off") {
		t.Errorf("%s offer: %+v", mime, out)
	}
	return out.UploadID
}

func putEncoded(t *testing.T, s *Server, id string, n int, encoding string, data []byte, want int) {
	t.Helper()
	req := httptest.NewRequest("PUT", fmt.Sprintf("/api/uploads/%s/parts/%d", id, n), bytes.NewReader(data))
	req.Header.Set("X-Part-Encoding", encoding)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("part %d: want %d got %d: %s", n, want, w.Code, w.Body.String())
	}
}

func TestPolicyAdmission(t *testing.T) {
	for _, mime := range []string{"image/jpeg", "audio/mpeg", "video/mp4", "x/unknown", ""} {
		s, _ := newTestServer(t)
		s.cfg.CompressionMode = "auto"
		newSession(t, s, mime, 10)
	}
	for mode, encoding := range map[string]string{"force": "raw", "off": "gzip"} {
		s, _ := newTestServer(t)
		s.cfg.CompressionMode = mode
		id := newSession(t, s, "image/jpeg", 10)
		body := strings.NewReader("0123456789")
		req := httptest.NewRequest("PUT", "/", body)
		req.Header.Set("X-Part-Encoding", encoding)
		w := httptest.NewRecorder()
		s.uploadPart(w, req, id, "1")
		if w.Code != 400 || body.Len() != 10 {
			t.Errorf("%s: %d, %d bytes left", mode, w.Code, body.Len())
		}
	}
}

func TestPolicyResume(t *testing.T) {
	s, _ := newTestServer(t)
	s.cfg.CompressionMode = "auto"
	id := newSession(t, s, "", 1025)
	putEncoded(t, s, id, 1, "raw", make([]byte, 1024), 204)
	s.cfg.CompressionMode = "force"
	putEncoded(t, s, id, 2, "raw", []byte{5}, 204)
	putEncoded(t, s, newSession(t, s, "", 1), 1, "raw", []byte{5}, 400)
}

func TestMixedRoundTrip(t *testing.T) {
	s, _ := newTestServer(t)
	s.cfg.CompressionMode = "auto"
	id := newSession(t, s, "video/mp4", 2048)
	data := append(bytes.Repeat([]byte{1}, 1024), bytes.Repeat([]byte{2}, 1024)...)
	encode := func(data []byte) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gz := encode(data[1024:])
	putEncoded(t, s, id, 2, "gzip", encode(data[1025:]), 400)
	putEncoded(t, s, id, 2, "gzip", append(bytes.Clone(gz), encode(nil)...), 400)
	putEncoded(t, s, id, 2, "gzip", gz, 204)
	putEncoded(t, s, id, 1, "raw", data[:1024], 204)
	putEncoded(t, s, id, 1, "raw", data[1024:], 409)
	putEncoded(t, s, id, 2, "raw", data[1024:], 400)
	for _, op := range []struct{ method, path string }{{"GET", "?peek=1"}, {"POST", "/complete"}} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(op.method, "/api/uploads/"+id+op.path, nil))
		var info struct {
			PartEncoding     string
			PartEncodings    map[int]string
			CompressionStats struct{ RawParts, GzipParts, OriginalBytes, StoredBytes int }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		c := info.CompressionStats
		if c.RawParts != 1 || c.GzipParts != 1 || c.OriginalBytes != 2048 || c.StoredBytes != 1024+len(gz) {
			t.Fatalf("%s stats %+v", op.method, c)
		}
		if op.method == "GET" && (info.PartEncoding != "mixed" || info.PartEncodings[1] != "raw" || info.PartEncodings[2] != "gzip") {
			t.Fatal(info)
		}
	}
	u, err := s.st.GetUpload(id)
	if err != nil || u.Checksum != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("hash: %+v %v", u, err)
	}
	req := httptest.NewRequest("GET", "/api/downloads/"+id, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("X-Transfer-Accept-Compressed", "gzip")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "" || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("ETag") == "" {
		t.Fatalf("mixed GET %d %v", w.Code, w.Header())
	}
	req.Header.Set("If-Range", w.Header().Get("ETag"))
	req.Header.Set("Range", "bytes=1000-1049")
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[1000:1050]) {
		t.Fatalf("range %d %v", w.Code, w.Body.Bytes())
	}
}

func TestCommittedCompressionMetrics(t *testing.T) {
	s, _ := newTestServer(t)
	s.cfg.CompressionMode = "auto"
	s.tracker = status.New()
	id := newSession(t, s, "", 10)
	putEncoded(t, s, id, 1, "raw", []byte{1}, 400)
	for i := 0; i < 2; i++ {
		putEncoded(t, s, id, 1, "raw", []byte("0123456789"), 204)
	}
	snap := s.tracker.Snapshot()
	if c := snap.Stored; c.RawParts != 1 || c.GzipParts != 0 || c.OriginalBytes != 10 || c.StoredBytes != 10 {
		t.Fatalf("duplicate or rejected part counted: %+v", c)
	}
}
