package httpx

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func addStoredPart(t *testing.T, srv *Server, id string, record []byte) {
	t.Helper()
	path := srv.st.PartPath(id, 1)
	if err := os.WriteFile(path, record, 0600); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(record))
	if err := srv.st.AddPart(id, 1, int64(len(record)), sum, path); err != nil {
		t.Fatal(err)
	}
}

func completeNoTicket(t *testing.T, srv *Server, id, token string, manifest []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/uploads/"+id+"/complete", bytes.NewReader(manifest))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Write-Token", token)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func TestCompleteEnforcesUploadQueue(t *testing.T) {
	record := makeRecord(128)
	manifest := []byte("encrypted-manifest")

	t.Run("missing ticket admits through queue and succeeds", func(t *testing.T) {
		srv, _ := newTestServer(t)
		u, token, err := srv.st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		addStoredPart(t, srv, u.ID, record)
		w := completeNoTicket(t, srv, u.ID, token, manifest)
		if w.Code != 200 {
			t.Fatalf("complete without ticket => %d %s", w.Code, w.Body)
		}
		got, err := srv.st.GetTransfer(u.ID)
		if err != nil || got.Status != "ready" {
			t.Fatalf("transfer not ready: %+v %v", got, err)
		}
		if c := srv.q.Counts(); c.UploadActive != 0 || c.UploadWaiting != 0 {
			t.Fatalf("queue slot leaked: %+v", c)
		}
	})

	t.Run("waiting upload rejected 409 until active", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, activeOut := postUploadCount(t, ts, 1)
		active := sessFrom(t, activeOut)

		u, token, err := srv.st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		addStoredPart(t, srv, u.ID, record)
		w := completeNoTicket(t, srv, u.ID, token, manifest)
		if w.Code != 409 {
			t.Fatalf("waiting complete => %d %s", w.Code, w.Body)
		}
		var reply struct{ Error struct{ Code string } }
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Error.Code != "upload_waiting" {
			t.Fatalf("expected recoverable queue code: %s", w.Body)
		}
		got, err := srv.st.GetTransfer(u.ID)
		if err != nil || got.Status != "uploading" {
			t.Fatalf("waiting complete changed state: %+v %v", got, err)
		}
		// Once the active slot frees, the waiting ticket is promoted and the
		// same Complete retry succeeds without a ticket header.
		srv.q.ReleaseUpload(active.id)
		w = completeNoTicket(t, srv, u.ID, token, manifest)
		if w.Code != 200 {
			t.Fatalf("promoted complete => %d %s", w.Code, w.Body)
		}
	})

	t.Run("queue full rejected 503", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, activeOut := postUploadCount(t, ts, 1)
		_ = sessFrom(t, activeOut)
		for i := 0; i < 20; i++ {
			if _, err := srv.q.AcquireUpload(fmt.Sprintf("wait-%d", i), 10); err != nil {
				t.Fatalf("fill waiting %d: %v", i, err)
			}
		}
		u, token, err := srv.st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		addStoredPart(t, srv, u.ID, record)
		w := completeNoTicket(t, srv, u.ID, token, manifest)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "30" {
			t.Fatalf("queue full complete => %d retry=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
		}
		got, err := srv.st.GetTransfer(u.ID)
		if err != nil || got.Status != "uploading" {
			t.Fatalf("queue full complete changed state: %+v %v", got, err)
		}
	})

	t.Run("ready idempotency bypasses queue", func(t *testing.T) {
		srv, _ := newTestServerCaps(t, 1, 1)
		u, token, err := srv.st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		addStoredPart(t, srv, u.ID, record)
		etag := fmt.Sprintf("%x", sha256.Sum256(record))
		if err := srv.st.CompleteTransfer(u.ID, manifest, int64(len(record)), etag); err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, activeOut := postUploadCount(t, ts, 1)
		_ = sessFrom(t, activeOut)
		for i := 0; i < 20; i++ {
			if _, err := srv.q.AcquireUpload(fmt.Sprintf("full-%d", i), 10); err != nil {
				t.Fatalf("fill waiting %d: %v", i, err)
			}
		}
		w := completeNoTicket(t, srv, u.ID, token, manifest)
		if w.Code != 200 {
			t.Fatalf("ready idempotent complete with full queue => %d %s", w.Code, w.Body)
		}
		var out struct {
			UploadID string `json:"uploadId"`
			ETag     string `json:"etag"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if out.UploadID != u.ID || out.ETag != quoteETag(etag) {
			t.Fatalf("idempotent response: %+v", out)
		}
	})
}
