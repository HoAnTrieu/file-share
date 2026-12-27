package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestStorageBudgetConcurrentAdmission(t *testing.T) {
	st, _ := newTestStore(t, time.Now())
	chunk := int64(1024)
	commit := int64(1024+GzipOverhead+EncryptionOverhead) + MaxManifestSize
	st.SetAdmissionConfig(commit, chunk)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := st.CreateTransferAdmitted(st.NewID(), 1, 7, "off", chunk)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d admissions, want one", accepted)
	}
}

func TestStorageBudgetDisabledAndReadyLifecycleRestart(t *testing.T) {
	now := time.Now()
	st, dir := newTestStore(t, now)
	if _, _, err := st.CreateTransfer(1, 7, "off"); err != nil {
		t.Fatal(err)
	}
	st.SetAdmissionConfig(1, 1024)
	// Disabled admission accepts transfers regardless of configured estimate.
	st.SetAdmissionConfig(0, 1024)
	if _, _, err := st.CreateTransfer(1, 7, "off"); err != nil {
		t.Fatal(err)
	}
	// Re-open verifies persisted uploading commitments survive process restart.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	st2.SetAdmissionConfig(MaxManifestSize+1024+GzipOverhead+EncryptionOverhead, 1024)
	if err := st2.AdmitTransfer(1, 1024); err == nil {
		t.Fatal("expected persisted transfers to consume budget")
	}
}

func TestStorageBudgetPhysicalIncludesExistingUploads(t *testing.T) {
	st, _ := newTestStore(t, time.Now())
	chunk := int64(1024)
	_, _, err := st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	st.SetAdmissionConfig(1<<40, chunk)
	commit := chunk + GzipOverhead + EncryptionOverhead + MaxManifestSize
	st.diskFree = func(string) (int64, error) { return FreeSpaceReserve + commit + commit - 1, nil }
	if err := st.AdmitTransfer(1, chunk); !errors.Is(err, ErrStorageBudget) {
		t.Fatalf("got %v, want ErrStorageBudget", err)
	}
}

func TestStorageBudgetReadyAndDeleteAccounting(t *testing.T) {
	st, _ := newTestStore(t, time.Now())
	chunk := int64(1024)
	tr, _, err := st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte("m")
	if err := st.CompleteTransfer(tr.ID, manifest, 100, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	st.SetAdmissionConfig(MaxManifestSize+100+chunk+GzipOverhead+EncryptionOverhead, chunk)
	if err := st.AdmitTransfer(1, chunk); err == nil {
		t.Fatal("ready transfer not counted")
	}
	// Existing ready links remain accounted until explicit deletion.
	if err := st.DeleteTransfer(tr.ID); err != nil {
		t.Fatal(err)
	}
	st.SetAdmissionConfig(MaxManifestSize+chunk+GzipOverhead+EncryptionOverhead, chunk)
	if err := st.AdmitTransfer(1, chunk); err != nil {
		t.Fatalf("delete did not free budget: %v", err)
	}
}

func TestStorageBudgetCleanupFreesStaleUpload(t *testing.T) {
	now := time.Now()
	st, _ := newTestStore(t, now)
	tr, _, err := st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE transfers SET updated_at=? WHERE id=?`, now.Add(-StaleUploadAge-time.Hour).Unix(), tr.ID); err != nil {
		t.Fatal(err)
	}
	st.SetAdmissionConfig(MaxManifestSize+1024+GzipOverhead+EncryptionOverhead, 1024)
	if err := st.AdmitTransfer(1, 1024); err == nil {
		t.Fatal("stale commitment not counted before cleanup")
	}
	if _, err := st.Cleanup(now); err != nil {
		t.Fatal(err)
	}
	if err := st.AdmitTransfer(1, 1024); err != nil {
		t.Fatalf("cleanup did not free budget: %v", err)
	}
}

func addPartFile(t *testing.T, st *Store, id string, n int, size int64) string {
	t.Helper()
	p := st.PartPath(id, n)
	data := bytes.Repeat([]byte{byte('a' + n)}, int(size))
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPart(id, n, size, sha256Hex(data), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCreateUploadExpiryChoice(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	for _, days := range []int{1, 3, 7} {
		u, token, err := st.CreateTransfer(1, days, "off")
		if err != nil {
			t.Fatal(days, err)
		}
		if token == "" || !st.VerifyWriteToken(u, token) {
			t.Fatal("missing write token")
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
		if _, _, err := st.CreateTransfer(1, bad, "off"); err != ErrInvalidExpiry {
			t.Fatalf("days %d: expected ErrInvalidExpiry, got %v", bad, err)
		}
	}
	for _, bad := range []int{0, -1, MaxParts + 1} {
		if _, _, err := st.CreateTransfer(bad, 7, "off"); err != ErrInvalidCount {
			t.Fatalf("count %d: expected ErrInvalidCount, got %v", bad, err)
		}
	}
}

func TestIsExpiredUsesStoreClock(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	u, _, err := st.CreateTransfer(1, 1, "off")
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
	expired, _, _ := st.CreateTransfer(1, 1, "off")
	addPartFile(t, st, expired.ID, 1, 400)

	// Stale incomplete: last activity 25h ago.
	st.now = func() time.Time { return fixed.Add(-25 * time.Hour) }
	stale, _, _ := st.CreateTransfer(1, 7, "off")
	addPartFile(t, st, stale.ID, 1, 300)

	// Active incomplete: activity now.
	st.now = func() time.Time { return fixed }
	active, _, _ := st.CreateTransfer(1, 7, "off")
	addPartFile(t, st, active.ID, 1, 200)

	// Completed and valid: must survive.
	valid, _, _ := st.CreateTransfer(1, 7, "off")
	addPartFile(t, st, valid.ID, 1, 100)
	if err := st.CompleteTransfer(valid.ID, []byte("manifest"), 100, sha256Hex([]byte("sum"))); err != nil {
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
	junk := filepath.Join(st.blobDir(active.ID), "junk.bin")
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
		if _, err := st.GetTransfer(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleted transfer %s still in metadata: %v", id, err)
		}
		if _, err := os.Stat(st.blobDir(id)); !os.IsNotExist(err) {
			t.Fatalf("deleted transfer %s still has files", id)
		}
	}
	for _, id := range []string{active.ID, valid.ID} {
		if _, err := st.GetTransfer(id); err != nil {
			t.Fatalf("live transfer %s was removed: %v", id, err)
		}
	}
	if _, err := os.Stat(junk); err != nil {
		t.Fatal("unknown file inside transfer dir was removed")
	}
}

func TestCleanupAllowsPartPublication(t *testing.T) {
	now := time.Now()
	st, _ := newTestStore(t, now)
	u, _, err := st.CreateTransfer(1, 1, "off")
	if err != nil {
		t.Fatal(err)
	}
	// The rename becomes visible before the metadata transaction commits.
	path := st.PartPath(u.ID, 1)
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
	u, _, _ := st.CreateTransfer(1, 7, "off")
	addPartFile(t, st, u.ID, 1, 100)
	if err := st.TouchTransfer(u.ID); err != nil {
		t.Fatal(err)
	}
	st.now = func() time.Time { return fixed }
	res, err := st.Cleanup(fixed)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total() != 0 {
		t.Fatalf("recent upload was removed: %+v", res)
	}
	if _, err := st.GetTransfer(u.ID); err != nil {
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
