package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestHoursRoundTripAndFinalizeExpiry(t *testing.T) {
	s, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	u, _, err := s.CreateE2EEHours(s.NewID(), 1, 5, "off")
	if err != nil {
		t.Fatal(err)
	}
	if u.ExpiryHours != 5 {
		t.Fatalf("ExpiryHours=%d", u.ExpiryHours)
	}
	if err := s.TouchTransfer(u.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if err := s.CompleteTransfer(u.ID, []byte("m"), MinRecordSize, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTransfer(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpiresAt != now.Unix()+5*3600 {
		t.Fatalf("expiry %d", got.ExpiresAt)
	}
	finalExpiry := got.ExpiresAt
	now = now.Add(time.Hour)
	if err := s.CompleteTransfer(u.ID, []byte("m"), MinRecordSize, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != ErrConflict {
		t.Fatalf("duplicate finalize = %v", err)
	}
	got, err = s.GetTransfer(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpiresAt != finalExpiry {
		t.Fatalf("retry changed expiry from %d to %d", finalExpiry, got.ExpiresAt)
	}
}

func TestV1MigrationPreservesRowsAndExpiry(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE schema_meta(key TEXT PRIMARY KEY,value TEXT NOT NULL); INSERT INTO schema_meta VALUES('schema','rc5-e2ee-v1'); CREATE TABLE transfers(id TEXT PRIMARY KEY,token_hash TEXT NOT NULL,compression_mode TEXT NOT NULL,count INTEGER NOT NULL,expiry_days INTEGER NOT NULL,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,status TEXT NOT NULL,manifest BLOB,manifest_size INTEGER NOT NULL DEFAULT 0,size INTEGER NOT NULL DEFAULT 0,etag TEXT,download_count INTEGER NOT NULL DEFAULT 0,download_limit INTEGER NOT NULL DEFAULT 0); CREATE TABLE transfer_parts(transfer_id TEXT NOT NULL,part_no INTEGER NOT NULL,stored_size INTEGER NOT NULL,sha256 TEXT NOT NULL,path TEXT NOT NULL,PRIMARY KEY(transfer_id,part_no)); INSERT INTO transfers(id,token_hash,compression_mode,count,expiry_days,created_at,updated_at,expires_at,status) VALUES('legacy','h','off',1,7,10,11,999,'ready');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.GetTransfer("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if u.ExpiresAt != 999 || u.ExpiryDays != 7 || u.ExpiryHours != 0 {
		t.Fatalf("changed legacy row: %+v", u)
	}
}

func TestHoursCleanupDeadlineRefreshAndExpiredAtBoundary(t *testing.T) {
	s, err := Open(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	u, _, err := s.CreateE2EEHours(s.NewID(), 1, 1, "off")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(23 * time.Hour)
	if err := s.TouchTransfer(u.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(23 * time.Hour)
	res, err := s.Cleanup(now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stale != 0 {
		t.Fatalf("refreshed upload stale: %+v", res)
	}
	now = now.Add(25 * time.Hour)
	res, err = s.Cleanup(now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total() != 1 {
		t.Fatalf("upload not cleaned: %+v", res)
	}
}
