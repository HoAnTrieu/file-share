package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T, now time.Time) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	st.now = func() time.Time { return now }
	t.Cleanup(func() { st.Close() })
	return st, dir
}

func addPartFile(t *testing.T, st *Store, id string, n int, size int64) string {
	t.Helper()
	p := filepath.Join(st.BlobDir(id), "part-000001")
	if err := os.WriteFile(p, make([]byte, size), 0644); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPart(id, n, size, "x", p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCreateUploadExpiryChoice(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	for _, days := range []int{1, 3, 7} {
		u, err := st.CreateUpload("f.bin", 100, "x", days)
		if err != nil {
			t.Fatal(days, err)
		}
		if u.ExpiryDays != days {
			t.Fatalf("expiryDays=%d, want %d", u.ExpiryDays, days)
		}
		want := fixed.Add(time.Duration(days) * 24 * time.Hour).Unix()
		if u.ExpiresAt != want {
			t.Fatalf("days %d: expiresAt=%d want %d", days, u.ExpiresAt, want)
		}
	}
	for _, bad := range []int{0, 2, 30, -1} {
		if _, err := st.CreateUpload("f.bin", 100, "x", bad); err != ErrInvalidExpiry {
			t.Fatalf("days %d: expected ErrInvalidExpiry, got %v", bad, err)
		}
	}
}

func TestIsExpiredUsesStoreClock(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	u, err := st.CreateUpload("f.bin", 1, "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	st.now = func() time.Time { return fixed.Add(time.Hour) }
	if st.IsExpired(u) {
		t.Fatal("expired too early")
	}
	st.now = func() time.Time { return fixed.Add(25 * time.Hour) }
	if !st.IsExpired(u) {
		t.Fatal("not expired after 25h")
	}
}

func TestCleanupRemovesExpiredStaleAndOrphans(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, dir := newTestStore(t, fixed)

	// Expired: created two days ago with a 1-day expiry.
	st.now = func() time.Time { return fixed.Add(-48 * time.Hour) }
	expired, _ := st.CreateUpload("expired.bin", 400, "x", 1)
	addPartFile(t, st, expired.ID, 1, 400)

	// Stale incomplete: last activity 25h ago.
	st.now = func() time.Time { return fixed.Add(-25 * time.Hour) }
	stale, _ := st.CreateUpload("stale.bin", 300, "x", 7)
	addPartFile(t, st, stale.ID, 1, 300)

	// Active incomplete: activity now.
	st.now = func() time.Time { return fixed }
	active, _ := st.CreateUpload("active.bin", 200, "x", 7)
	addPartFile(t, st, active.ID, 1, 200)

	// Completed and valid: must survive.
	valid, _ := st.CreateUpload("valid.bin", 100, "x", 7)
	addPartFile(t, st, valid.ID, 1, 100)
	if err := st.CompleteUpload(valid.ID, "sum"); err != nil {
		t.Fatal(err)
	}

	// Orphan upload directory with a valid app ID, plus an unknown file in a
	// live upload dir (which must survive because it is not a part file).
	orphanDir := filepath.Join(dir, "blobs", st.NewID())
	if err := os.MkdirAll(orphanDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "part-000001"), make([]byte, 50), 0644); err != nil {
		t.Fatal(err)
	}
	junk := filepath.Join(st.BlobDir(active.ID), "junk.bin")
	if err := os.WriteFile(junk, make([]byte, 25), 0644); err != nil {
		t.Fatal(err)
	}

	st.now = func() time.Time { return fixed }
	res, err := st.Cleanup(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Expired != 1 || res.Stale != 1 || res.Orphans != 1 {
		t.Fatalf("result=%+v, want expired=1 stale=1 orphans=1", res)
	}
	if res.BytesFreed < 750 {
		t.Fatalf("bytes freed=%d, want >=750", res.BytesFreed)
	}

	for _, id := range []string{expired.ID, stale.ID} {
		if _, err := st.GetUpload(id); err == nil {
			t.Fatalf("deleted upload %s still in metadata", id)
		}
		if _, err := os.Stat(st.BlobDir(id)); !os.IsNotExist(err) {
			t.Fatalf("deleted upload %s still has files", id)
		}
	}
	for _, id := range []string{active.ID, valid.ID} {
		if _, err := st.GetUpload(id); err != nil {
			t.Fatalf("live upload %s was removed: %v", id, err)
		}
	}
	if _, err := os.Stat(junk); err != nil {
		t.Fatal("unknown file inside upload dir was removed")
	}
}

func TestCleanupAllowsPartPublication(t *testing.T) {
	now := time.Now()
	st, _ := newTestStore(t, now)
	u, err := st.CreateUpload("publishing.bin", 1, "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	// The rename becomes visible before the metadata transaction commits.
	path := filepath.Join(st.BlobDir(u.ID), "part-000001")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Cleanup(now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cleanup removed a part being published: %v", err)
	}
	if res, err := st.Cleanup(now.Add(2 * time.Hour)); err != nil || res.Orphans != 1 {
		t.Fatalf("abandoned part not collected: %+v, %v", res, err)
	}
}

func TestCleanupKeepsUnknownRootFiles(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, dir := newTestStore(t, fixed)

	unknown := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(unknown, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	dot := filepath.Join(dir, ".keep")
	if err := os.WriteFile(dot, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	lost := filepath.Join(dir, "lost+found")
	if err := os.MkdirAll(lost, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lost, "keep"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	// Unknown directories/files inside blobs that do not match our ID/prefix
	// must also survive.
	unknownBlobDir := filepath.Join(dir, "blobs", "not-an-upload")
	if err := os.MkdirAll(unknownBlobDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unknownBlobDir, "keep"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	blobDot := filepath.Join(dir, "blobs", ".hidden")
	if err := os.WriteFile(blobDot, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := st.Cleanup(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total() != 0 {
		t.Fatalf("cleanup touched unknown files: %+v", res)
	}
	for _, p := range []string{unknown, dot, filepath.Join(lost, "keep"), filepath.Join(unknownBlobDir, "keep"), blobDot} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("unknown path was removed: %s", p)
		}
	}
}

func TestCleanupKeepsRecentIncompleteUpload(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	u, _ := st.CreateUpload("recent.bin", 100, "x", 7)
	addPartFile(t, st, u.ID, 1, 100)
	// One minute before the cutoff: must survive.
	st.TouchUpload(u.ID)
	st.now = func() time.Time { return fixed }
	res, err := st.Cleanup(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total() != 0 {
		t.Fatalf("recent upload was removed: %+v", res)
	}
	if _, err := st.GetUpload(u.ID); err != nil {
		t.Fatal("recent upload missing")
	}
}

func TestEnsureFreeSpaceGuard(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	st.diskFree = func(string) (int64, error) { return 300 * 1024 * 1024, nil }

	if err := st.EnsureFreeSpace(50 * 1024 * 1024); err != nil {
		t.Fatalf("50MB should fit: %v", err)
	}
	if err := st.EnsureFreeSpace(200 * 1024 * 1024); err == nil {
		t.Fatal("200MB + 200MB reserve should be rejected")
	}
	st.diskFree = func(string) (int64, error) { return 0, os.ErrPermission }
	if err := st.EnsureFreeSpace(10 * 1024 * 1024); err != nil {
		t.Fatalf("unknown free space should not block: %v", err)
	}
}
