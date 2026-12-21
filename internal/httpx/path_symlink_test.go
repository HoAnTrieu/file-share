package httpx

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func symlinkAvailable(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		return false
	}
	return true
}

func TestRC5HTTPPathSymlink(t *testing.T) {
	if !symlinkAvailable(t) {
		t.Skip("symlinks unsupported on this host")
	}
	record := makeRecord(128)
	manifest := []byte("encrypted-manifest")

	t.Run("ready leaf symlink blocked for metadata manifest stream and complete", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		uploadAndComplete(t, ts, s, record)
		partPath := srv.st.PartPath(s.id, 1)
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(partPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, partPath); err != nil {
			t.Skipf("symlink failed: %v", err)
		}
		for _, url := range []string{
			ts.URL + "/api/downloads/" + s.id + "?info=1",
			ts.URL + "/api/downloads/" + s.id + "?manifest=1",
			ts.URL + "/api/downloads/" + s.id,
		} {
			resp, err := http.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusInternalServerError {
				t.Fatalf("symlinked ready GET %s => %d", url, resp.StatusCode)
			}
		}
		if code, _ := completeRecord(t, ts.URL, s, manifest); code != 409 {
			t.Fatalf("symlinked ready complete => %d", code)
		}
	})

	t.Run("uploading leaf symlink blocked for replay and complete", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		if code := putRecord(t, ts.URL, s, 1, record); code != 204 {
			t.Fatalf("put %d", code)
		}
		partPath := srv.st.PartPath(s.id, 1)
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(partPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, partPath); err != nil {
			t.Skipf("symlink failed: %v", err)
		}
		if code := putRecord(t, ts.URL, s, 1, record); code != 409 {
			t.Fatalf("replay over symlink => %d", code)
		}
		if code, _ := completeRecord(t, ts.URL, s, manifest); code != 409 {
			t.Fatalf("complete over symlink => %d", code)
		}
		tr, err := srv.st.GetTransfer(s.id)
		if err != nil || tr.Status != "uploading" {
			t.Fatalf("symlink complete changed state: %+v %v", tr, err)
		}
	})

	t.Run("transfer directory symlink blocked for PUT", func(t *testing.T) {
		srv, _ := newTestServer(t)
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUploadCount(t, ts, 1)
		s := sessFrom(t, out)
		blobDir := filepath.Dir(srv.st.PartPath(s.id, 1))
		if err := os.RemoveAll(blobDir); err != nil {
			t.Fatal(err)
		}
		outsideDir := t.TempDir()
		if err := os.Symlink(outsideDir, blobDir); err != nil {
			t.Skipf("symlink failed: %v", err)
		}
		if code := putRecord(t, ts.URL, s, 1, record); code < 400 {
			t.Fatalf("PUT through transfer-dir symlink => %d", code)
		}
		if entries, _ := os.ReadDir(outsideDir); len(entries) != 0 {
			t.Fatalf("external directory was modified: %v", entries)
		}
	})
}
