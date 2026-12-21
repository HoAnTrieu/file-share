package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type rc5Session struct {
	UploadID        string
	WriteToken      string
	CompressionMode string
	ChunkSize       int
	TotalParts      int
	ExpiresAt       int64
	TicketID        string
}

func rc5CreateHTTP(t *testing.T, baseURL string, count, expiryDays int) (int, rc5Session) {
	t.Helper()
	body := fmt.Sprintf(`{"version":"e2ee-v1","count":%d,"expiryDays":%d}`, count, expiryDays)
	resp, err := http.Post(baseURL+"/api/uploads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw map[string]any
	json.NewDecoder(resp.Body).Decode(&raw)
	s := rc5Session{}
	if v, ok := raw["uploadId"].(string); ok {
		s.UploadID = v
	}
	if v, ok := raw["writeToken"].(string); ok {
		s.WriteToken = v
	}
	if v, ok := raw["compressionMode"].(string); ok {
		s.CompressionMode = v
	}
	if v, ok := raw["chunkSize"].(float64); ok {
		s.ChunkSize = int(v)
	}
	if v, ok := raw["totalParts"].(float64); ok {
		s.TotalParts = int(v)
	}
	if v, ok := raw["expiresAt"].(float64); ok {
		s.ExpiresAt = int64(v)
	}
	if q, ok := raw["queue"].(map[string]any); ok {
		if v, ok := q["ticketId"].(string); ok {
			s.TicketID = v
		}
	}
	return resp.StatusCode, s
}

func rc5Do(t *testing.T, method, url string, body []byte, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func rc5Put(t *testing.T, baseURL string, s rc5Session, partNo int, body []byte) *http.Response {
	t.Helper()
	headers := map[string]string{
		"Content-Type":    "application/octet-stream",
		"X-Write-Token":   s.WriteToken,
		"X-Upload-Ticket": s.TicketID,
	}
	return rc5Do(t, "PUT", fmt.Sprintf("%s/api/uploads/%s/parts/%d", baseURL, s.UploadID, partNo), body, headers)
}

func rc5Complete(t *testing.T, baseURL string, s rc5Session, manifest []byte, token string) *http.Response {
	t.Helper()
	headers := map[string]string{
		"Content-Type":    "application/octet-stream",
		"X-Write-Token":   token,
		"X-Upload-Ticket": s.TicketID,
	}
	return rc5Do(t, "POST", fmt.Sprintf("%s/api/uploads/%s/complete", baseURL, s.UploadID), manifest, headers)
}

func rc5Record(n int, fill byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = fill + byte(i%17)
	}
	return b
}

func rc5UploadOne(t *testing.T, baseURL string, record, manifest []byte) (rc5Session, string) {
	t.Helper()
	code, s := rc5CreateHTTP(t, baseURL, 1, 7)
	if code != 201 {
		t.Fatalf("create code=%d", code)
	}
	resp := rc5Put(t, baseURL, s, 1, record)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("put code=%d", resp.StatusCode)
	}
	resp = rc5Complete(t, baseURL, s, manifest, s.WriteToken)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("complete code=%d", resp.StatusCode)
	}
	var out struct {
		UploadID string `json:"uploadId"`
		ETag     string `json:"etag"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.UploadID != s.UploadID || out.ETag == "" {
		t.Fatalf("complete response: %+v", out)
	}
	return s, out.ETag
}

func TestRC5API(t *testing.T) {
	t.Run("reject rc4 contract and invalid create fields", func(t *testing.T) {
		srv, _ := newTestServer(t)
		h := srv.Handler()
		for _, body := range []string{
			`{"name":"f.txt","size":10,"mime":"text/plain","expiryDays":7}`,
			`{"version":"e2ee-v0","count":1,"expiryDays":7}`,
			`{"version":"e2ee-v1","count":1,"expiryDays":7,"name":"f.txt"}`,
			`{"version":"e2ee-v1","count":1,"expiryDays":7,"mime":"text/plain"}`,
			`{"version":"e2ee-v1","count":1,"expiryDays":7,"key":"AAAA"}`,
		} {
			req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(body))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 400 {
				t.Fatalf("body %s => %d %s", body, w.Code, w.Body)
			}
		}
	})

	t.Run("count bounds", func(t *testing.T) {
		srv, _ := newTestServer(t)
		for _, count := range []int{0, 2561, -1} {
			body := fmt.Sprintf(`{"version":"e2ee-v1","count":%d,"expiryDays":7}`, count)
			req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(body))
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != 400 {
				t.Fatalf("count %d => %d %s", count, w.Code, w.Body)
			}
		}
		for _, days := range []int{0, 2, 8} {
			body := fmt.Sprintf(`{"version":"e2ee-v1","count":1,"expiryDays":%d}`, days)
			req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(body))
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != 400 {
				t.Fatalf("expiry %d => %d", days, w.Code)
			}
		}
	})

	t.Run("wrong or missing write token rejected", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, s := rc5CreateHTTP(t, ts.URL, 1, 7)
		record := rc5Record(64, 1)
		manifest := []byte("manifest")
		for _, token := range []string{"", "wrong", s.WriteToken + "x"} {
			req := httptest.NewRequest("GET", "/api/uploads/"+s.UploadID, nil)
			if token != "" {
				req.Header.Set("X-Write-Token", token)
			}
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("status token %q => %d", token, w.Code)
			}
			if resp := rc5Do(t, "PUT", ts.URL+"/api/uploads/"+s.UploadID+"/parts/1", record, map[string]string{
				"Content-Type": "application/octet-stream", "X-Write-Token": token, "X-Upload-Ticket": s.TicketID,
			}); resp.StatusCode != http.StatusForbidden {
				resp.Body.Close()
				t.Fatalf("put token %q => %d", token, resp.StatusCode)
			} else {
				resp.Body.Close()
			}
			if resp := rc5Complete(t, ts.URL, s, manifest, token); resp.StatusCode != http.StatusForbidden {
				resp.Body.Close()
				t.Fatalf("complete token %q => %d", token, resp.StatusCode)
			} else {
				resp.Body.Close()
			}
			req = httptest.NewRequest("DELETE", "/api/uploads/"+s.UploadID, nil)
			if token != "" {
				req.Header.Set("X-Write-Token", token)
			}
			w = httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("delete token %q => %d", token, w.Code)
			}
		}
		req := httptest.NewRequest("GET", "/api/uploads/"+s.UploadID, nil)
		req.Header.Set("X-Write-Token", s.WriteToken)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("authorized status => %d %s", w.Code, w.Body)
		}
		var st map[string]any
		json.Unmarshal(w.Body.Bytes(), &st)
		if st["uploadId"] != s.UploadID || int(st["totalParts"].(float64)) != 1 || st["compressionMode"] == nil || st["expiresAt"] == nil || st["parts"] == nil {
			t.Fatalf("status response fields: %v", st)
		}
		// Wrong-token attempts must not have created parts.
		if parts, _ := srv.st.ListParts(s.UploadID); len(parts) != 0 {
			t.Fatalf("wrong token wrote parts: %+v", parts)
		}
	})

	t.Run("record size boundaries", func(t *testing.T) {
		srv, _ := newTestServer(t)
		h := srv.Handler()
		create := httptest.NewRecorder()
		h.ServeHTTP(create, httptest.NewRequest("POST", "/api/uploads",
			strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7}`)))
		var raw map[string]any
		json.Unmarshal(create.Body.Bytes(), &raw)
		if create.Code != 201 {
			t.Fatalf("create %d %s", create.Code, create.Body)
		}
		s := rc5Session{
			UploadID:   raw["uploadId"].(string),
			WriteToken: raw["writeToken"].(string),
			TicketID:   raw["queue"].(map[string]any)["ticketId"].(string),
		}
		// Use a direct handler so the oversized body is never sent over a socket.
		put := func(size int) *httptest.ResponseRecorder {
			req := httptest.NewRequest("PUT", "/api/uploads/"+s.UploadID+"/parts/1", bytes.NewReader(make([]byte, size)))
			req.Header.Set("Content-Type", "application/octet-stream")
			req.Header.Set("X-Write-Token", s.WriteToken)
			req.Header.Set("X-Upload-Ticket", s.TicketID)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w
		}
		if w := put(29); w.Code != 400 {
			t.Fatalf("29-byte record => %d %s", w.Code, w.Body)
		}
		if w := put(4259870); w.Code != 413 {
			t.Fatalf("4259870-byte record => %d %s", w.Code, w.Body)
		}
		if w := put(30); w.Code != 204 {
			t.Fatalf("30-byte record => %d %s", w.Code, w.Body)
		}
	})

	t.Run("immutable parts and replay", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, s := rc5CreateHTTP(t, ts.URL, 1, 7)
		record := rc5Record(128, 9)
		if resp := rc5Put(t, ts.URL, s, 1, record); resp.StatusCode != 204 {
			resp.Body.Close()
			t.Fatalf("first put %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		if resp := rc5Put(t, ts.URL, s, 1, record); resp.StatusCode != 204 {
			resp.Body.Close()
			t.Fatalf("replay put %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		changed := append([]byte(nil), record...)
		changed[0] ^= 0xff
		if resp := rc5Put(t, ts.URL, s, 1, changed); resp.StatusCode != 409 {
			resp.Body.Close()
			t.Fatalf("changed put %d, want 409", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		parts, err := srv.st.ListParts(s.UploadID)
		if err != nil || len(parts) != 1 || parts[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(record)) {
			t.Fatalf("part changed: %+v %v", parts, err)
		}
	})

	t.Run("manifest 512 KiB limit", func(t *testing.T) {
		srv, _ := newTestServer(t)
		h := srv.Handler()
		create := httptest.NewRecorder()
		h.ServeHTTP(create, httptest.NewRequest("POST", "/api/uploads",
			strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":7}`)))
		var raw map[string]any
		json.Unmarshal(create.Body.Bytes(), &raw)
		if create.Code != 201 {
			t.Fatalf("create %d %s", create.Code, create.Body)
		}
		s := rc5Session{
			UploadID:   raw["uploadId"].(string),
			WriteToken: raw["writeToken"].(string),
			TicketID:   raw["queue"].(map[string]any)["ticketId"].(string),
		}
		record := rc5Record(64, 3)
		req := httptest.NewRequest("PUT", "/api/uploads/"+s.UploadID+"/parts/1", bytes.NewReader(record))
		req.Header.Set("X-Write-Token", s.WriteToken)
		req.Header.Set("X-Upload-Ticket", s.TicketID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 204 {
			t.Fatalf("put %d", w.Code)
		}
		req = httptest.NewRequest("POST", "/api/uploads/"+s.UploadID+"/complete", bytes.NewReader(make([]byte, 524289)))
		req.Header.Set("X-Write-Token", s.WriteToken)
		req.Header.Set("X-Upload-Ticket", s.TicketID)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 413 {
			t.Fatalf("oversized manifest => %d %s", w.Code, w.Body)
		}
		req = httptest.NewRequest("GET", "/api/uploads/"+s.UploadID, nil)
		req.Header.Set("X-Write-Token", s.WriteToken)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var st map[string]any
		json.Unmarshal(w.Body.Bytes(), &st)
		if w.Code != 200 || st["status"] != "uploading" {
			t.Fatalf("oversized manifest changed state: %d %v", w.Code, st)
		}
	})

	t.Run("idempotent complete and post-complete immutability", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, s := rc5CreateHTTP(t, ts.URL, 1, 7)
		record := rc5Record(256, 5)
		manifest := []byte("encrypted-manifest-bytes")
		if resp := rc5Put(t, ts.URL, s, 1, record); resp.StatusCode != 204 {
			resp.Body.Close()
			t.Fatalf("put %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		complete := func(m []byte) (int, string) {
			resp := rc5Complete(t, ts.URL, s, m, s.WriteToken)
			defer resp.Body.Close()
			var out struct {
				UploadID string `json:"uploadId"`
				ETag     string `json:"etag"`
			}
			json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out.ETag
		}
		code, etag := complete(manifest)
		if code != 200 || etag == "" {
			t.Fatalf("complete => %d %q", code, etag)
		}
		wantETag := `"` + fmt.Sprintf("%x", sha256.Sum256(record)) + `"`
		if etag != wantETag {
			t.Fatalf("etag=%q want %q", etag, wantETag)
		}
		if code2, etag2 := complete(manifest); code2 != 200 || etag2 != etag {
			t.Fatalf("idempotent complete => %d %q", code2, etag2)
		}
		if code3, _ := complete([]byte("different-manifest")); code3 != 409 {
			t.Fatalf("different manifest after complete => %d", code3)
		}
		if resp := rc5Put(t, ts.URL, s, 1, record); resp.StatusCode != 409 {
			resp.Body.Close()
			t.Fatalf("put after complete => %d", resp.StatusCode)
		} else {
			resp.Body.Close()
		}
		// Manifest endpoint returns the exact encrypted manifest.
		resp := rc5Do(t, "GET", ts.URL+"/api/downloads/"+s.UploadID+"?manifest=1", nil, nil)
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !bytes.Equal(got, manifest) ||
			resp.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("manifest fetch: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), got)
		}
		// Info exposes only server-observable metadata.
		resp = rc5Do(t, "GET", ts.URL+"/api/downloads/"+s.UploadID+"?info=1", nil, nil)
		var info map[string]any
		json.NewDecoder(resp.Body).Decode(&info)
		resp.Body.Close()
		if resp.StatusCode != 200 || info["version"] != "e2ee-v1" || info["id"] != s.UploadID ||
			int(info["count"].(float64)) != 1 || int64(info["size"].(float64)) != int64(len(record)) ||
			info["etag"] != wantETag {
			t.Fatalf("info: %d %v", resp.StatusCode, info)
		}
		for _, leaked := range []string{"name", "mime", "sha256", "writeToken"} {
			if _, ok := info[leaked]; ok {
				t.Fatalf("info leaked %q: %v", leaked, info)
			}
		}
	})

	t.Run("expired transfer rejected on upload and download", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		record := rc5Record(64, 2)
		s, _ := rc5UploadOne(t, ts.URL, record, []byte("manifest"))
		execFixture(t, srv, "UPDATE transfers SET expires_at=1 WHERE id=?", s.UploadID)
		resp := rc5Do(t, "GET", ts.URL+"/api/downloads/"+s.UploadID+"?info=1", nil, nil)
		resp.Body.Close()
		if resp.StatusCode != 410 {
			t.Fatalf("expired info => %d", resp.StatusCode)
		}
		// Recreate expired uploading state to check status/manifest paths too.
		_, s2 := rc5CreateHTTP(t, ts.URL, 1, 7)
		execFixture(t, srv, "UPDATE transfers SET expires_at=1 WHERE id=?", s2.UploadID)
		req := httptest.NewRequest("GET", "/api/uploads/"+s2.UploadID, nil)
		req.Header.Set("X-Write-Token", s2.WriteToken)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != 410 {
			t.Fatalf("expired upload status => %d", w.Code)
		}
	})
}

func TestRC5Resume(t *testing.T) {
	record := rc5Record(5000, 7)
	manifest := []byte("manifest-data")
	etagFor := func(b []byte) string {
		return `"` + fmt.Sprintf("%x", sha256.Sum256(b)) + `"`
	}

	t.Run("range 206 416 and no HTTP gzip", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		s, _ := rc5UploadOne(t, ts.URL, record, manifest)
		url := ts.URL + "/api/downloads/" + s.UploadID
		resp := rc5Do(t, "GET", url, nil, map[string]string{
			"Accept-Encoding":              "gzip",
			"X-Transfer-Accept-Compressed": "gzip",
		})
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !bytes.Equal(got, record) ||
			resp.Header.Get("Content-Encoding") != "" ||
			resp.Header.Get("ETag") != etagFor(record) ||
			resp.Header.Get("Accept-Ranges") != "bytes" ||
			resp.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("full GET %d headers=%v", resp.StatusCode, resp.Header)
		}
		for _, tc := range []struct {
			hdr          string
			code         int
			want         []byte
			contentRange string
		}{
			{"bytes=100-199", 206, record[100:200], "bytes 100-199/5000"},
			{"bytes=4900-", 206, record[4900:], "bytes 4900-4999/5000"},
			{"bytes=-100", 206, record[4900:], "bytes 4900-4999/5000"},
			{"bytes=0-0", 206, record[:1], "bytes 0-0/5000"},
			{"bytes=0-1,4-5", 416, nil, "bytes */5000"},
			{"bytes=abc-10", 416, nil, "bytes */5000"},
			{"bytes=900-800", 416, nil, "bytes */5000"},
		} {
			resp := rc5Do(t, "GET", url, nil, map[string]string{"Range": tc.hdr})
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.code || resp.Header.Get("Content-Range") != tc.contentRange ||
				(tc.code == 206 && !bytes.Equal(body, tc.want)) {
				t.Fatalf("%s: status=%d range=%q body=%d", tc.hdr, resp.StatusCode, resp.Header.Get("Content-Range"), len(body))
			}
		}
	})

	t.Run("If-Range", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		s, _ := rc5UploadOne(t, ts.URL, record, manifest)
		url := ts.URL + "/api/downloads/" + s.UploadID
		resp := rc5Do(t, "GET", url, nil, map[string]string{
			"Range": "bytes=100-199", "If-Range": etagFor(record),
		})
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 || !bytes.Equal(got, record[100:200]) {
			t.Fatalf("matching If-Range => %d body=%d", resp.StatusCode, len(got))
		}
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"Range": "bytes=100-199", "If-Range": `"old-etag"`,
		})
		got, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !bytes.Equal(got, record) || resp.Header.Get("Content-Range") != "" {
			t.Fatalf("stale If-Range => %d body=%d", resp.StatusCode, len(got))
		}
	})

	t.Run("single-use resume token at offset zero", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		s, _ := rc5UploadOne(t, ts.URL, record, manifest)
		url := ts.URL + "/api/downloads/" + s.UploadID
		etag := etagFor(record)
		resp := rc5Do(t, "GET", url, nil, map[string]string{"X-Download-Resume": "new"})
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		token := resp.Header.Get("X-Download-Resume")
		if resp.StatusCode != 200 || token == "" {
			t.Fatalf("initial token: %d %q", resp.StatusCode, token)
		}
		// Resume from exactly offset 0 after an interrupted part is allowed.
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token, "Range": "bytes=0-", "If-Range": etag,
		})
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		token2 := resp.Header.Get("X-Download-Resume")
		if resp.StatusCode != 206 || !bytes.Equal(got, record) || token2 == "" || token2 == token {
			t.Fatalf("resume at 0: %d body=%d token=%q", resp.StatusCode, len(got), token2)
		}
		// The old token is consumed once admitted, even at offset zero.
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token, "Range": "bytes=0-", "If-Range": etag,
		})
		resp.Body.Close()
		if resp.StatusCode != 412 {
			t.Fatalf("replayed token => %d", resp.StatusCode)
		}
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": "forged", "Range": "bytes=0-", "If-Range": etag,
		})
		resp.Body.Close()
		if resp.StatusCode != 412 {
			t.Fatalf("forged token => %d", resp.StatusCode)
		}
		// Resume from a later offset, then reject moving backwards.
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token2, "Range": "bytes=200-", "If-Range": etag,
		})
		got, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		token3 := resp.Header.Get("X-Download-Resume")
		if resp.StatusCode != 206 || !bytes.Equal(got, record[200:]) || token3 == "" {
			t.Fatalf("resume at 200: %d body=%d", resp.StatusCode, len(got))
		}
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token3, "Range": "bytes=100-", "If-Range": etag,
		})
		resp.Body.Close()
		if resp.StatusCode != 412 {
			t.Fatalf("backwards resume => %d", resp.StatusCode)
		}
		// Rejected backwards attempt did not consume token3: same offset retry
		// at the token's own offset is accepted.
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token3, "Range": "bytes=200-", "If-Range": etag,
		})
		got, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 || !bytes.Equal(got, record[200:]) {
			t.Fatalf("same-offset retry: %d len=%d", resp.StatusCode, len(got))
		}
	})

	t.Run("queue and download count", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 4, 1)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		s, _ := rc5UploadOne(t, ts.URL, record, manifest)
		url := ts.URL + "/api/downloads/" + s.UploadID
		etag := etagFor(record)
		execFixture(t, srv, "UPDATE transfers SET download_limit=2 WHERE id=?", s.UploadID)

		// Single resume session does not consume extra quota.
		resp := rc5Do(t, "GET", url, nil, map[string]string{"X-Download-Resume": "new"})
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		token := resp.Header.Get("X-Download-Resume")
		if resp.StatusCode != 200 || token == "" {
			t.Fatalf("first download: %d", resp.StatusCode)
		}
		resp = rc5Do(t, "GET", url, nil, map[string]string{
			"X-Download-Resume": token, "Range": "bytes=0-", "If-Range": etag,
		})
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 {
			t.Fatalf("resume retry: %d", resp.StatusCode)
		}
		// Second fresh download uses the second quota unit.
		resp = rc5Do(t, "GET", url, nil, map[string]string{"X-Download-Resume": "new"})
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("second download: %d", resp.StatusCode)
		}
		resp = rc5Do(t, "GET", url, nil, map[string]string{"X-Download-Resume": "new"})
		resp.Body.Close()
		if resp.StatusCode != 429 {
			t.Fatalf("third download: %d", resp.StatusCode)
		}
		tr, err := srv.st.GetTransfer(s.UploadID)
		if err != nil || tr.DownloadCount != 2 {
			t.Fatalf("download count: %+v %v", tr, err)
		}

		// Queue route and ticket query still work.
		s2, _ := rc5UploadOne(t, ts.URL, record, manifest)
		url2 := ts.URL + "/api/downloads/" + s2.UploadID
		resp = rc5Do(t, "POST", url2+"/queue", nil, nil)
		var q1 map[string]any
		json.NewDecoder(resp.Body).Decode(&q1)
		resp.Body.Close()
		if resp.StatusCode != 200 || q1["state"] != "active" {
			t.Fatalf("queue reservation: %d %v", resp.StatusCode, q1)
		}
		ticket := q1["ticketId"].(string)
		resp = rc5Do(t, "GET", url2, nil, nil)
		var q2 map[string]any
		json.NewDecoder(resp.Body).Decode(&q2)
		resp.Body.Close()
		if resp.StatusCode != 202 || q2["state"] != "waiting" || int(q2["position"].(float64)) != 2 {
			t.Fatalf("second queued download: %d %v", resp.StatusCode, q2)
		}
		srv.q.Cancel(q2["ticketId"].(string))
		resp = rc5Do(t, "GET", url2+"?ticket="+ticket, nil, map[string]string{
			"Range": "bytes=100-199", "If-Range": etagFor(record),
		})
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 206 || !bytes.Equal(got, record[100:200]) {
			t.Fatalf("ticket download: %d len=%d", resp.StatusCode, len(got))
		}
		if c := srv.q.Counts(); c.DownloadActive != 0 {
			t.Fatalf("download slot leaked: %+v", c)
		}
	})
}
