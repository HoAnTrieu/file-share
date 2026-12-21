package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRC5PartLifecycleAndPathErrors(t *testing.T) {
	fixed := time.Now()
	st, _ := newTestStore(t, fixed)
	u, _, err := st.CreateTransfer(2, 7, "auto")
	if err != nil {
		t.Fatal(err)
	}
	record1 := bytes.Repeat([]byte("first-part"), 4)
	record2 := bytes.Repeat([]byte("second-part"), 4)

	f, tempRel, err := st.CreatePartTemp(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(record1); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.CommitPartTemp(u.ID, tempRel, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.RemovePartTemp(tempRel); err != nil {
		t.Fatalf("removing committed temp path should be idempotent: %v", err)
	}
	if got, err := os.ReadFile(st.PartPath(u.ID, 1)); err != nil || !bytes.Equal(got, record1) {
		t.Fatalf("committed part content: %q %v", got, err)
	}

	if err := st.AddPart(u.ID, 1, int64(len(record1)), sha256Hex(record1), st.PartPath(u.ID, 99)); err == nil {
		t.Fatal("AddPart accepted non-canonical path")
	}
	if err := st.AddPart(u.ID, 1, int64(len(record1)), "not-a-hash", st.PartPath(u.ID, 1)); err == nil {
		t.Fatal("AddPart accepted invalid hash")
	}
	if err := st.AddPart(u.ID, 0, int64(len(record1)), sha256Hex(record1), st.PartPath(u.ID, 0)); err == nil {
		t.Fatal("AddPart accepted invalid part number")
	}
	if err := st.AddPart(u.ID, 1, int64(len(record1)), sha256Hex(record1), st.PartPath(u.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.PartPath(u.ID, 2), record2, 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPart(u.ID, 2, int64(len(record2)), sha256Hex(record2), st.PartPath(u.ID, 2)); err != nil {
		t.Fatal(err)
	}
	if got := st.StoredBytes(u.ID); got != int64(len(record1)+len(record2)) {
		t.Fatalf("StoredBytes=%d", got)
	}
	info, err := st.StatPart(u.ID, 1)
	if err != nil || info.Size() != int64(len(record1)) {
		t.Fatalf("StatPart: %v %v", info, err)
	}
	rf, err := st.OpenPart(u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := os.ReadFile(st.PartPath(u.ID, 2))
	rf.Close()
	if readErr != nil || !bytes.Equal(got, record2) {
		t.Fatalf("second part read: %q %v", got, readErr)
	}
	opened, err := st.OpenPart(u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	got = make([]byte, len(record1))
	if _, err := opened.Read(got); err != nil {
		opened.Close()
		t.Fatal(err)
	}
	opened.Close()
	if !bytes.Equal(got, record1) {
		t.Fatal("OpenPart returned wrong bytes")
	}
	if _, err := st.StatPart(u.ID, 3); err == nil {
		t.Fatal("StatPart accepted missing part")
	}
	if f, err := st.OpenPart(u.ID, 3); err == nil {
		f.Close()
		t.Fatal("OpenPart accepted missing part")
	}
	if err := st.RemovePart(u.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StatPart(u.ID, 2); err == nil {
		t.Fatal("RemovePart left blob behind")
	}
	if err := st.RemovePart(u.ID, 2); err != nil {
		t.Fatalf("RemovePart should be idempotent: %v", err)
	}
	if err := st.RemovePartTemp("../escape"); err == nil {
		t.Fatal("RemovePartTemp accepted escaping path")
	}
	if err := st.CommitPartTemp(u.ID, "../escape", 1); err == nil {
		t.Fatal("CommitPartTemp accepted escaping temp path")
	}
	if _, _, err := st.CreatePartTemp("bad-id"); err == nil {
		t.Fatal("CreatePartTemp accepted invalid transfer id")
	}

	if err := st.CompleteTransfer(u.ID, nil, int64(len(record1)), sha256Hex(record1)); err == nil {
		t.Fatal("CompleteTransfer accepted empty manifest")
	}
	if err := st.CompleteTransfer(u.ID, []byte("manifest"), 0, sha256Hex(record1)); err == nil {
		t.Fatal("CompleteTransfer accepted zero size")
	}
	if err := st.CompleteTransfer(u.ID, []byte("manifest"), int64(len(record1)), "bad"); err == nil {
		t.Fatal("CompleteTransfer accepted invalid etag")
	}
	if err := st.CompleteTransfer(st.NewID(), []byte("manifest"), int64(len(record1)), sha256Hex(record1)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CompleteTransfer missing => %v", err)
	}
	if err := st.CompleteTransfer(u.ID, []byte("manifest"), int64(len(record1)), sha256Hex(record1)); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTransfer(u.ID, []byte("manifest"), int64(len(record1)), sha256Hex(record1)); !errors.Is(err, ErrConflict) {
		t.Fatalf("second CompleteTransfer => %v", err)
	}
	execFixture(t, st, "UPDATE transfers SET download_limit=1 WHERE id=?", u.ID)
	if err := st.IncrementDownload(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.IncrementDownload(u.ID); !errors.Is(err, ErrDownloadLimit) {
		t.Fatalf("download limit => %v", err)
	}
	if got, err := st.GetTransfer(u.ID); err != nil || got.DownloadCount != 1 {
		t.Fatalf("download count: %+v %v", got, err)
	}

	// Bounded metadata projection ignores invalid/clamped windows sensibly.
	if list, err := st.ListTransferSummaries(0, -4); err != nil || len(list) != 1 {
		t.Fatalf("default summary list: %v %v", list, err)
	}
	if list, err := st.ListTransferSummaries(1000, 0); err != nil || len(list) != 1 {
		t.Fatalf("clamped summary list: %v %v", list, err)
	}
	if list, err := st.ListTransferSummaries(1, 5); err != nil || len(list) != 0 {
		t.Fatalf("offset summary list: %v %v", list, err)
	}
	if list, err := st.ListTransferSummaries(1, 0); err != nil || len(list) != 1 || list[0].ID != u.ID || list[0].ETag == "" {
		t.Fatalf("summary fields: %+v %v", list, err)
	}
}

func TestRC5BlobRootAndDeleteGuards(t *testing.T) {
	t.Run("blobs path must be a safe directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "blobs"), []byte("not a dir"), 0600); err != nil {
			t.Fatal(err)
		}
		if st, err := Open(dir, 0); err == nil {
			st.Close()
			t.Fatal("Open accepted a regular file as blobs root")
		}
	})

	t.Run("blobs symlink rejected", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		requireSymlink(t, outside, filepath.Join(dir, "blobs"))
		if st, err := Open(dir, 0); err == nil {
			st.Close()
			t.Fatal("Open accepted a symlinked blobs root")
		}
	})

	t.Run("delete removes tree and keeps outside symlink target", func(t *testing.T) {
		st, _ := newTestStore(t, time.Now())
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		part := st.PartPath(u.ID, 1)
		if err := os.WriteFile(part, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
		nested := filepath.Join(st.blobDir(u.ID), "nested")
		if err := os.MkdirAll(nested, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "extra"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteTransfer(u.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetTransfer(u.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deleted transfer metadata remains: %v", err)
		}
		if _, err := os.Stat(st.blobDir(u.ID)); !os.IsNotExist(err) {
			t.Fatalf("blob dir remains: %v", err)
		}

		u2, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		link := st.PartPath(u2.ID, 1)
		if err := os.Symlink(outside, link); err != nil {
			// Outside deletion target must survive when symlinks are available.
			if err := st.DeleteTransfer(u2.ID); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := st.DeleteTransfer(u2.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Fatalf("delete followed symlink to external target: %v", err)
		}
	})

	t.Run("tampered part metadata rejected", func(t *testing.T) {
		st, _ := newTestStore(t, time.Now())
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		record := bytes.Repeat([]byte("r"), MinRecordSize)
		part := st.PartPath(u.ID, 1)
		if err := os.WriteFile(part, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.AddPart(u.ID, 1, int64(len(record)), sha256Hex(record), part); err != nil {
			t.Fatal(err)
		}
		if err := st.CompleteTransfer(u.ID, []byte("manifest"), int64(len(record)), sha256Hex(record)); err != nil {
			t.Fatal(err)
		}
		execFixture(t, st, "UPDATE transfer_parts SET path=? WHERE transfer_id=? AND part_no=1",
			filepath.Join(t.TempDir(), "outside"), u.ID)
		if _, _, err := st.ValidateReady(u.ID); err == nil {
			t.Fatal("ValidateReady accepted tampered part path")
		}
	})
}
