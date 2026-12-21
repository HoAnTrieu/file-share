package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func execFixture(t *testing.T, st *Store, query string, args ...any) {
	t.Helper()
	if _, err := st.db.Exec(query, args...); err != nil {
		t.Fatalf("SQL fixture: %v", err)
	}
}

func TestRC5CleanupSnapshotDBFailurePreservesParts(t *testing.T) {
	for _, mode := range []string{"query", "scan"} {
		t.Run(mode, func(t *testing.T) {
			fixed := time.Now()
			st, _ := newTestStore(t, fixed)
			u, _, err := st.CreateTransfer(1, 7, "off")
			if err != nil {
				t.Fatal(err)
			}
			part := st.PartPath(u.ID, 1)
			data := bytes.Repeat([]byte("valid-part"), 4)
			if err := os.WriteFile(part, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := st.AddPart(u.ID, 1, int64(len(data)), sha256Hex(data), part); err != nil {
				t.Fatal(err)
			}
			old := fixed.Add(-2 * time.Hour)
			if err := os.Chtimes(part, old, old); err != nil {
				t.Fatal(err)
			}
			// Break only the parts snapshot; transfers queries still work.
			execFixture(t, st, `DROP TABLE transfer_parts`)
			if mode == "scan" {
				execFixture(t, st, `CREATE TABLE transfer_parts (path TEXT)`)
				execFixture(t, st, `INSERT INTO transfer_parts(path) VALUES (NULL)`)
			}
			if _, err := st.Cleanup(fixed); err == nil {
				t.Fatalf("Cleanup hid metadata snapshot %s failure", mode)
			}
			if _, err := os.Stat(part); err != nil {
				t.Fatalf("valid part deleted after DB snapshot %s failure: %v", mode, err)
			}
		})
	}
}

func TestRC5CleanupRechecksPartReferenceUnderLock(t *testing.T) {
	fixed := time.Now()
	st, _ := newTestStore(t, fixed)
	u, _, err := st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	part := st.PartPath(u.ID, 1)
	data := bytes.Repeat([]byte("committed-part"), 4)
	if err := os.WriteFile(part, data, 0600); err != nil {
		t.Fatal(err)
	}
	old := fixed.Add(-2 * time.Hour)
	if err := os.Chtimes(part, old, old); err != nil {
		t.Fatal(err)
	}
	// The snapshot does not contain the part yet; while cleanup waits for the
	// per-transfer lock, a concurrent commit records it in SQLite.
	locked := false
	lock := func(id string) func() {
		if id == u.ID && !locked {
			locked = true
			if err := st.AddPart(u.ID, 1, int64(len(data)), sha256Hex(data), part); err != nil {
				t.Errorf("simulated concurrent commit: %v", err)
			}
		}
		return func() {}
	}
	if _, err := st.CleanupWithLock(fixed, lock); err != nil {
		t.Fatal(err)
	}
	if !locked {
		t.Fatal("cleanup did not take the per-transfer lock before orphan action")
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("valid part deleted despite concurrent DB commit: %v", err)
	}
	if _, err := st.GetPart(u.ID, 1); err != nil {
		t.Fatalf("part metadata missing: %v", err)
	}
}

func TestRC5RootSurvivesDirectorySwap(t *testing.T) {
	t.Run("commit uses root rename", func(t *testing.T) {
		st, dir := newTestStore(t, time.Now())
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		tmp, tmpRel, err := st.CreatePartTemp(u.ID)
		if err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte("commit-data"), 4)
		if _, err := tmp.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := tmp.Close(); err != nil {
			t.Fatal(err)
		}
		blobs := filepath.Join(dir, "blobs")
		oldBlobs := filepath.Join(dir, "blobs-old")
		if err := os.Rename(blobs, oldBlobs); err != nil {
			t.Fatal(err)
		}
		swappedDir := filepath.Join(blobs, u.ID)
		if err := os.MkdirAll(swappedDir, 0755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(swappedDir, "part-000001")
		if err := os.WriteFile(sentinel, []byte("swapped"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.CommitPartTemp(u.ID, tmpRel, 1); err != nil {
			t.Fatalf("commit through swapped path failed: %v", err)
		}
		if got, err := os.ReadFile(sentinel); err != nil || string(got) != "swapped" {
			t.Fatalf("swapped directory was modified: %q %v", got, err)
		}
		got, err := os.ReadFile(filepath.Join(oldBlobs, u.ID, "part-000001"))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("original root commit missing: %q %v", got, err)
		}
	})

	t.Run("delete uses root removeall", func(t *testing.T) {
		st, dir := newTestStore(t, time.Now())
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(st.PartPath(u.ID, 1), []byte("orig"), 0600); err != nil {
			t.Fatal(err)
		}
		blobs := filepath.Join(dir, "blobs")
		oldBlobs := filepath.Join(dir, "blobs-old")
		if err := os.Rename(blobs, oldBlobs); err != nil {
			t.Fatal(err)
		}
		swappedDir := filepath.Join(blobs, u.ID)
		if err := os.MkdirAll(swappedDir, 0755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(swappedDir, "sentinel")
		if err := os.WriteFile(sentinel, []byte("swapped"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteTransfer(u.ID); err != nil {
			t.Fatalf("delete through swapped path failed: %v", err)
		}
		if got, err := os.ReadFile(sentinel); err != nil || string(got) != "swapped" {
			t.Fatalf("swapped directory was modified: %q %v", got, err)
		}
		if _, err := os.Stat(filepath.Join(oldBlobs, u.ID)); !os.IsNotExist(err) {
			t.Fatalf("original root transfer dir still present: %v", err)
		}
	})

	t.Run("janitor uses root operations", func(t *testing.T) {
		fixed := time.Now()
		st, dir := newTestStore(t, fixed)
		if _, _, err := st.CreateTransfer(1, 7, "off"); err != nil {
			t.Fatal(err)
		}
		blobs := filepath.Join(dir, "blobs")
		oldBlobs := filepath.Join(dir, "blobs-old")
		if err := os.Rename(blobs, oldBlobs); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(blobs, 0755); err != nil {
			t.Fatal(err)
		}
		swappedID := st.NewID()
		swappedDir := filepath.Join(blobs, swappedID)
		if err := os.MkdirAll(swappedDir, 0755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(swappedDir, "part-000001")
		if err := os.WriteFile(sentinel, []byte("swapped"), 0600); err != nil {
			t.Fatal(err)
		}
		oldTime := fixed.Add(-2 * time.Hour)
		if err := os.Chtimes(sentinel, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Cleanup(fixed); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(sentinel); err != nil || string(got) != "swapped" {
			t.Fatalf("janitor modified swapped directory: %q %v", got, err)
		}
	})
}
