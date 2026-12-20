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
// so migration can be exercised against realistic old data.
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

func partColumn(db *sql.DB, table, column string) (typ string, dflt sql.NullString, ok bool) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return "", dflt, false
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name string
		var typ string
		var d sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &d, &pk); err != nil {
			return "", dflt, false
		}
		if name == column {
			return typ, d, true
		}
	}
	return "", dflt, false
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

func TestMigrateLegacyPartsSchema(t *testing.T) {
	dir := t.TempDir()
	createLegacyDB(t, dir)
	// Exercise the parts safeguard independently of the uploads policy guard.
	db, err := sql.Open("sqlite", filepath.Join(dir, "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE uploads ADD COLUMN compression_mode TEXT NOT NULL DEFAULT 'off'`); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer st.Close()

	typ, dflt, ok := partColumn(st.db, "parts", "stored_size")
	if !ok || typ != "INTEGER" {
		t.Fatalf("stored_size column missing or wrong type: ok=%v type=%q", ok, typ)
	}
	typ, dflt, ok = partColumn(st.db, "parts", "encoding")
	if !ok || typ != "TEXT" {
		t.Fatalf("encoding column missing or wrong type: ok=%v type=%q", ok, typ)
	}
	if !dflt.Valid || dflt.String != "'raw'" {
		t.Fatalf("encoding default = %v, want 'raw'", dflt)
	}

	// Legacy rows must read back as raw parts occupying their logical size.
	p, err := st.GetPart("legacyupload0000000000", 1)
	if err != nil {
		t.Fatalf("get legacy part: %v", err)
	}
	if p.Size != 700 || p.StoredSize != 700 {
		t.Fatalf("legacy part size=%d storedSize=%d, want 700/700", p.Size, p.StoredSize)
	}
	if p.Encoding != EncodingRaw {
		t.Fatalf("legacy part encoding=%q, want %q", p.Encoding, EncodingRaw)
	}
	if p.Checksum != "" {
		t.Fatalf("legacy part checksum=%q, want empty", p.Checksum)
	}

	parts, err := st.ListParts("legacyupload0000000000")
	if err != nil {
		t.Fatalf("list legacy parts: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("got %d legacy parts, want 2", len(parts))
	}
	if parts[1].Size != 534 || parts[1].StoredSize != 534 || parts[1].Encoding != EncodingRaw {
		t.Fatalf("legacy part 2 metadata wrong: %+v", parts[1])
	}
	if parts[1].Checksum != "abc" {
		t.Fatalf("legacy checksum=%q, want abc", parts[1].Checksum)
	}

	// Migrating again (fresh Open) must be a no-op rather than resetting data.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir, 0)
	if err != nil {
		t.Fatalf("reopen migrated db: %v", err)
	}
	defer st2.Close()
	again, err := st2.GetPart("legacyupload0000000000", 1)
	if err != nil {
		t.Fatalf("get part after reopen: %v", err)
	}
	if again.StoredSize != 700 || again.Encoding != EncodingRaw {
		t.Fatalf("re-migration altered part: %+v", again)
	}
}

func TestAddPartAndAddEncodedPartRoundtrip(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, dir := newTestStore(t, fixed)
	u, err := st.CreateUpload("f.bin", 2000, "x", 7)
	if err != nil {
		t.Fatal(err)
	}

	rawPath := filepath.Join(st.BlobDir(u.ID), "part-000001")
	encPath := filepath.Join(st.BlobDir(u.ID), "part-000002")
	if err := st.AddPart(u.ID, 1, 1000, "rawsum", rawPath); err != nil {
		t.Fatal(err)
	}
	if err := st.AddEncodedPart(u.ID, 2, 1000, 400, "gzip", "encsum", encPath); err != nil {
		t.Fatal(err)
	}

	raw, err := st.GetPart(u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if raw.Size != 1000 || raw.StoredSize != 1000 || raw.Encoding != EncodingRaw {
		t.Fatalf("raw part metadata: %+v", raw)
	}
	if raw.Checksum != "rawsum" || raw.Path != rawPath {
		t.Fatalf("raw part fields: %+v", raw)
	}

	enc, err := st.GetPart(u.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if enc.Size != 1000 || enc.StoredSize != 400 || enc.Encoding != "gzip" {
		t.Fatalf("encoded part metadata: %+v", enc)
	}
	if enc.Checksum != "encsum" || enc.Path != encPath {
		t.Fatalf("encoded part fields: %+v", enc)
	}

	parts, err := st.ListParts(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 {
		t.Fatalf("got %d parts, want 2", len(parts))
	}
	if parts[0].PartNo != 1 || parts[1].PartNo != 2 {
		t.Fatalf("parts not ordered by part_no: %+v", parts)
	}
	if parts[0].Encoding != EncodingRaw || parts[1].Encoding != "gzip" {
		t.Fatalf("list metadata lost encoding: %+v", parts)
	}
	if parts[0].StoredSize != 1000 || parts[1].StoredSize != 400 {
		t.Fatalf("list metadata lost stored size: %+v", parts)
	}

	// Encoded metadata must survive a reopen (migration must not reset it).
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
	if enc2.StoredSize != 400 || enc2.Encoding != "gzip" || enc2.Size != 1000 {
		t.Fatalf("encoded part changed after reopen: %+v", enc2)
	}
}

func TestUploadPolicyReopen(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"off", "auto", "force"} {
		if _, err := st.CreateUploadWithMode(mode, "file", 100, "image/png", 1, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	uploads, err := st.ListUploads()
	if err != nil || len(uploads) != 3 {
		t.Fatalf("uploads: %v %v", uploads, err)
	}
	for _, u := range uploads {
		item, err := st.GetUpload(u.ID)
		if err != nil || item.CompressionMode != u.ID || u.CompressionMode != u.ID {
			t.Fatalf("policy: %+v %+v %v", u, item, err)
		}
	}
}

func TestAddEncodedPartDefaults(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	u, err := st.CreateUpload("f.bin", 500, "x", 7)
	if err != nil {
		t.Fatal(err)
	}

	// Empty encoding and zero stored size mean "raw, same as logical size".
	if err := st.AddEncodedPart(u.ID, 1, 500, 0, "", "s1", filepath.Join(st.BlobDir(u.ID), "part-000001")); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetPart(u.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if p.Encoding != EncodingRaw {
		t.Fatalf("empty encoding stored as %q, want %q", p.Encoding, EncodingRaw)
	}
	if p.StoredSize != 500 {
		t.Fatalf("storedSize=%d, want fall back to 500", p.StoredSize)
	}

	// AddPart remains a thin wrapper producing identical raw metadata.
	if err := st.AddPart(u.ID, 2, 250, "s2", filepath.Join(st.BlobDir(u.ID), "part-000002")); err != nil {
		t.Fatal(err)
	}
	q, err := st.GetPart(u.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if q.Encoding != EncodingRaw || q.StoredSize != 250 || q.Checksum != "s2" {
		t.Fatalf("AddPart wrapper metadata: %+v", q)
	}
}
