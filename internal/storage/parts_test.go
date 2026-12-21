package storage

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// createLegacyDB builds a metadata database with the pre-encoding parts schema
// so rejection of old volumes can be exercised against realistic old data.
func createLegacyDB(t *testing.T, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		`CREATE TABLE uploads (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			size INTEGER NOT NULL,
			mime TEXT,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			expiry_days INTEGER NOT NULL DEFAULT 7,
			updated_at INTEGER NOT NULL DEFAULT 0,
			download_count INTEGER NOT NULL DEFAULT 0,
			download_limit INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			checksum TEXT
		);`,
		`CREATE TABLE parts (
			upload_id TEXT NOT NULL,
			part_no INTEGER NOT NULL,
			size INTEGER NOT NULL,
			checksum TEXT,
			path TEXT NOT NULL,
			PRIMARY KEY (upload_id, part_no),
			FOREIGN KEY (upload_id) REFERENCES uploads(id) ON DELETE CASCADE
		);`,
		`INSERT INTO uploads (id,name,size,mime,created_at,expires_at,expiry_days,updated_at,status)
			VALUES ('legacyupload0000000000','old.bin',1234,'application/octet-stream',1,9999999999,7,1,'ready');`,
		`INSERT INTO parts (upload_id,part_no,size,checksum,path)
			VALUES ('legacyupload0000000000',1,700,NULL,'/tmp/part-000001');`,
		`INSERT INTO parts (upload_id,part_no,size,checksum,path)
			VALUES ('legacyupload0000000000',2,534,'abc','/tmp/part-000002');`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("legacy schema setup: %v", err)
		}
	}
}

func TestRejectPreRC4WithoutModifyingStorage(t *testing.T) {
	dir := t.TempDir()
	createLegacyDB(t, dir)
	path := filepath.Join(dir, "meta.sqlite")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir, 0)
	if st != nil {
		st.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "fresh data directory") {
		t.Errorf("expected guidance to use fresh storage, got %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("old database changed or unreadable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "blobs")); !os.IsNotExist(err) {
		t.Errorf("unexpected blob directory on incompatible volume: %v", err)
	}
}

func TestAddPartAndListRoundtrip(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, dir := newTestStore(t, fixed)
	u, _, err := st.CreateTransfer(2, 7, "auto")
	if err != nil {
		t.Fatal(err)
	}

	p1 := st.PartPath(u.ID, 1)
	p2 := st.PartPath(u.ID, 2)
	h1 := sha256Hex([]byte("first"))
	h2 := sha256Hex([]byte("second"))
	if err := st.AddPart(u.ID, 1, 12, h1, p1); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPart(u.ID, 2, 24, h2, p2); err != nil {
		t.Fatal(err)
	}

	raw, err := st.GetPart(u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if raw.StoredSize != 12 || raw.SHA256 != h1 || raw.Path != p1 || raw.PartNo != 1 {
		t.Fatalf("part metadata: %+v", raw)
	}

	parts, err := st.ListParts(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[0].PartNo != 1 || parts[1].PartNo != 2 ||
		parts[0].SHA256 != h1 || parts[1].SHA256 != h2 || parts[1].StoredSize != 24 {
		t.Fatalf("parts not ordered or missing fields: %+v", parts)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	enc2, err := st2.GetPart(u.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if enc2.StoredSize != 24 || enc2.SHA256 != h2 || enc2.PartNo != 2 {
		t.Fatalf("part changed after reopen: %+v", enc2)
	}
}

func TestUploadPolicyReopen(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, mode := range []string{"off", "auto", "force"} {
		tr, _, err := st.CreateTransfer(1, 1, mode)
		if err != nil {
			t.Fatal(err)
		}
		ids[tr.ID] = mode
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	transfers, err := st.ListTransferSummaries(4, 0)
	if err != nil || len(transfers) != 3 {
		t.Fatalf("transfers: %v %v", transfers, err)
	}
	for id, mode := range ids {
		item, err := st.GetTransfer(id)
		if err != nil || item.CompressionMode != mode {
			t.Fatalf("policy: %+v %v want %s", item, err, mode)
		}
	}
}
