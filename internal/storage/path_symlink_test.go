package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func requireSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unsupported on this host: %v", err)
	}
}

func TestRC5PathSymlinks(t *testing.T) {
	fixed := time.Now()
	st, _ := newTestStore(t, fixed)
	record := bytes.Repeat([]byte("safe-ciphertext"), 4)

	t.Run("leaf symlink escapes ready validation", func(t *testing.T) {
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		partPath := st.PartPath(u.ID, 1)
		if err := os.WriteFile(partPath, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.AddPart(u.ID, 1, int64(len(record)), sha256Hex(record), partPath); err != nil {
			t.Fatal(err)
		}
		if err := st.CompleteTransfer(u.ID, []byte("manifest"), int64(len(record)), sha256Hex(record)); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(partPath); err != nil {
			t.Fatal(err)
		}
		requireSymlink(t, outside, partPath)
		if _, _, err := st.ValidateReady(u.ID); err == nil {
			t.Fatal("ValidateReady followed a leaf symlink outside the blob root")
		}
		if _, err := st.StatPart(u.ID, 1); err == nil {
			t.Fatal("StatPart followed a leaf symlink")
		}
		if f, err := st.OpenPart(u.ID, 1); err == nil {
			f.Close()
			t.Fatal("OpenPart followed a leaf symlink")
		}
	})

	t.Run("transfer directory symlink escapes writes", func(t *testing.T) {
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(st.BlobDir(u.ID)); err != nil {
			t.Fatal(err)
		}
		outsideDir := t.TempDir()
		requireSymlink(t, outsideDir, st.BlobDir(u.ID))
		if f, _, err := st.CreatePartTemp(u.ID); err == nil {
			f.Close()
			t.Fatal("CreatePartTemp wrote through a transfer directory symlink")
		}
		if _, err := st.StatPart(u.ID, 1); err == nil {
			t.Fatal("StatPart entered a transfer directory symlink")
		}
		if entries, _ := os.ReadDir(outsideDir); len(entries) != 0 {
			t.Fatalf("external directory was modified through symlink: %v", entries)
		}
	})

	t.Run("commit does not replace a leaf symlink", func(t *testing.T) {
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		tmp, tmpRel, err := st.CreatePartTemp(u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tmp.Write(record); err != nil {
			t.Fatal(err)
		}
		if err := tmp.Close(); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, []byte("must-not-change"), 0600); err != nil {
			t.Fatal(err)
		}
		requireSymlink(t, outside, st.PartPath(u.ID, 1))
		if err := st.CommitPartTemp(u.ID, tmpRel, 1); err == nil {
			t.Fatal("CommitPartTemp replaced a leaf symlink")
		}
		got, err := os.ReadFile(outside)
		if err != nil || string(got) != "must-not-change" {
			t.Fatalf("external file changed: %q %v", got, err)
		}
		_ = st.RemovePartTemp(tmpRel)
	})
}
