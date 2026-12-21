package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum[:])
}

// TestRC5Storage covers the rc.5 storage invariants: rc.4 databases are never
// modified, interrupted/missing blobs are never served, and disk space is
// reserved before concurrent writes.
func TestRC5Storage(t *testing.T) {
	t.Run("old rc4 database remains byte-identical", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "meta.sqlite")
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		stmts := []string{
			`PRAGMA journal_mode=DELETE;`,
			`CREATE TABLE uploads (
				id TEXT PRIMARY KEY, name TEXT NOT NULL, size INTEGER NOT NULL,
				mime TEXT, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
				expiry_days INTEGER NOT NULL DEFAULT 7, updated_at INTEGER NOT NULL DEFAULT 0,
				download_count INTEGER NOT NULL DEFAULT 0, download_limit INTEGER NOT NULL DEFAULT 0,
				compression_mode TEXT NOT NULL DEFAULT 'off', status TEXT NOT NULL, checksum TEXT
			);`,
			`CREATE TABLE parts (
				upload_id TEXT NOT NULL, part_no INTEGER NOT NULL, size INTEGER NOT NULL,
				stored_size INTEGER NOT NULL DEFAULT 0, encoding TEXT NOT NULL DEFAULT 'raw',
				checksum TEXT, path TEXT NOT NULL, PRIMARY KEY (upload_id, part_no)
			);`,
			`INSERT INTO uploads (id,name,size,mime,created_at,expires_at,expiry_days,updated_at,status,compression_mode)
				VALUES ('legacyupload0000000000','secret.txt',10,'text/plain',1,9999999999,7,1,'ready','auto');`,
			`INSERT INTO parts (upload_id,part_no,size,stored_size,encoding,path)
				VALUES ('legacyupload0000000000',1,10,10,'raw','/tmp/part-000001');`,
		}
		for _, s := range stmts {
			if _, err := db.Exec(s); err != nil {
				db.Close()
				t.Fatalf("legacy setup: %v", err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		st, err := Open(dir, 0)
		if st != nil {
			st.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "fresh data directory") {
			t.Fatalf("expected fresh data directory error, got %v", err)
		}
		after, err := os.ReadFile(dbPath)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("old database changed or unreadable: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "blobs")); !os.IsNotExist(err) {
			t.Fatalf("blob directory created on rejected volume: %v", err)
		}
	})

	t.Run("crash and missing blob are never served", func(t *testing.T) {
		fixed := time.Now()
		st, _ := newTestStore(t, fixed)

		tr, token, err := st.CreateTransfer(1, 7, "auto")
		if err != nil {
			t.Fatal(err)
		}
		if token == "" || !st.VerifyWriteToken(tr, token) || st.VerifyWriteToken(tr, token+"x") {
			t.Fatal("write token check failed")
		}
		record := bytes.Repeat([]byte("ciphertext-record"), 8)
		partPath := filepath.Join(st.BlobDir(tr.ID), "part-000001")
		if err := os.WriteFile(partPath, record, 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.AddPart(tr.ID, 1, int64(len(record)), sha256Hex(record), partPath); err != nil {
			t.Fatal(err)
		}
		manifest := []byte("encrypted-manifest")
		if err := st.CompleteTransfer(tr.ID, manifest, int64(len(record)), sha256Hex(record)); err != nil {
			t.Fatal(err)
		}
		gotT, parts, err := st.ValidateReady(tr.ID)
		if err != nil || gotT == nil || len(parts) != 1 || parts[0].SHA256 != sha256Hex(record) {
			t.Fatalf("valid ready transfer rejected: %+v %+v %v", gotT, parts, err)
		}
		if !bytes.Equal(gotT.Manifest, manifest) {
			t.Fatal("manifest not stored")
		}

		// Missing blob: ready row stays for expiry cleanup but is not served.
		if err := os.Remove(partPath); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ValidateReady(tr.ID); err == nil {
			t.Fatal("missing blob accepted as ready")
		}
		// Truncated blob: size mismatch is detected before serving.
		if err := os.WriteFile(partPath, record[:7], 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ValidateReady(tr.ID); err == nil {
			t.Fatal("truncated blob accepted as ready")
		}
		// Corrupt ready row is retained until its expiry cleanup.
		if res, err := st.Cleanup(fixed.Add(time.Hour)); err != nil || res.Total() != 0 {
			t.Fatalf("cleanup removed corrupt ready early: %+v %v", res, err)
		}
		if _, err := st.GetTransfer(tr.ID); err != nil {
			t.Fatalf("ready row removed early: %v", err)
		}

		// Crash between rename and DB commit: file without metadata survives the
		// grace window and is later collected as an orphan.
		u2, _, err := st.CreateTransfer(1, 7, "auto")
		if err != nil {
			t.Fatal(err)
		}
		orphan := filepath.Join(st.BlobDir(u2.ID), "part-000001")
		if err := os.WriteFile(orphan, record, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Cleanup(fixed.Add(30 * time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(orphan); err != nil {
			t.Fatalf("fresh uncommitted part removed during grace period: %v", err)
		}
		res, err := st.Cleanup(fixed.Add(2 * time.Hour))
		if err != nil || res.Orphans != 1 {
			t.Fatalf("abandoned part not collected: %+v %v", res, err)
		}
		if _, err := os.Stat(orphan); !os.IsNotExist(err) {
			t.Fatalf("orphan still present: %v", err)
		}

		// Once expired, the corrupt ready transfer is removed with its blobs.
		if _, err := st.Cleanup(fixed.Add(8 * 24 * time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetTransfer(tr.ID); err != ErrNotFound {
			t.Fatalf("expired corrupt transfer still present: %v", err)
		}
		if _, err := os.Stat(st.BlobDir(tr.ID)); !os.IsNotExist(err) {
			t.Fatalf("expired blob directory still present: %v", err)
		}
	})

	t.Run("disk full and concurrent write reservations", func(t *testing.T) {
		st, _ := newTestStore(t, time.Now())
		st.diskFree = func(string) (int64, error) { return FreeSpaceReserve + 150, nil }

		release1, err := st.ReserveWrite(100)
		if err != nil {
			t.Fatalf("first reservation should fit: %v", err)
		}
		if _, err := st.ReserveWrite(60); err == nil {
			t.Fatal("second concurrent reservation exceeded free space")
		}
		if err := st.EnsureFreeSpace(60); err == nil {
			t.Fatal("EnsureFreeSpace ignored an active write reservation")
		}
		release1()
		release2, err := st.ReserveWrite(60)
		if err != nil {
			t.Fatalf("released space not reusable: %v", err)
		}
		release2()

		st.diskFree = func(string) (int64, error) { return FreeSpaceReserve + 10, nil }
		if _, err := st.ReserveWrite(11); err == nil {
			t.Fatal("reservation past reserve accepted")
		}
		// Unknown free space does not block, but write errors are handled by
		// callers and never commit a partial blob.
		st.diskFree = func(string) (int64, error) { return 0, os.ErrPermission }
		rel, err := st.ReserveWrite(1 << 30)
		if err != nil {
			t.Fatalf("unknown free space blocked write: %v", err)
		}
		rel()
	})
}
