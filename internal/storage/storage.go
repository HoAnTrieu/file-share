package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	DefaultExpiryDays = 7
	StaleUploadAge    = 24 * time.Hour
	CleanupInterval   = 30 * time.Minute
	FreeSpaceReserve  = int64(200 * 1024 * 1024)
)

var ErrInvalidExpiry = errors.New("expiryDays must be 1, 3 or 7")
var ErrDownloadLimit = errors.New("download limit reached")

func ValidExpiryDays(d int) bool { return d == 1 || d == 3 || d == 7 }

type Upload struct {
	ID              string
	Name            string
	Size            int64
	MIME            string
	CreatedAt       int64
	ExpiresAt       int64
	ExpiryDays      int
	UpdatedAt       int64
	DownloadCount   int64
	DownloadLimit   int64
	CompressionMode string
	Status          string
	Checksum        string
}

// EncodingRaw is the encoding label stored for plain, unprocessed parts.
const EncodingRaw = "raw"

type Part struct {
	UploadID string
	PartNo   int
	Size     int64
	Checksum string
	Path     string
	// StoredSize is the number of bytes the part occupies on disk. It equals
	// Size for raw parts and may differ for encoded ones.
	StoredSize int64
	// Encoding identifies how the part is stored, e.g. "raw" or "gzip".
	Encoding string
}

// CleanupResult reports what a cleanup pass removed.
type CleanupResult struct {
	Expired    int
	Stale      int
	Orphans    int
	BytesFreed int64
}

func (r CleanupResult) Total() int { return r.Expired + r.Stale + r.Orphans }

type Store struct {
	db       *sql.DB
	dir      string
	short    int
	chunk    int
	now      func() time.Time
	diskFree func(string) (int64, error)
}

func Open(dataDir string, shortExpiry int) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "meta.sqlite")
	if err := checkUploadSchema(dbPath); err != nil {
		return nil, err
	}
	blobDir := filepath.Join(dataDir, "blobs")
	if err := os.MkdirAll(blobDir, 0755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{
		db:       db,
		dir:      dataDir,
		short:    shortExpiry,
		now:      time.Now,
		diskFree: diskFreeBytes,
	}, nil
}

// Check existing metadata before enabling WAL or performing any schema writes.
// Pre-rc.4 uploads have no saved policy and cannot safely inherit today's mode.
func checkUploadSchema(path string) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var incompatible bool
	err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='uploads')
		AND NOT EXISTS(SELECT 1 FROM pragma_table_info('uploads') WHERE name='compression_mode')`).Scan(&incompatible)
	if err != nil {
		return fmt.Errorf("checking upload schema: %w", err)
	}
	if incompatible {
		return errors.New("incompatible upload database: use a fresh data directory for rc.4; keep the old volume separate")
	}
	return nil
}

func migrate(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS uploads (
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
			compression_mode TEXT NOT NULL DEFAULT 'off',
			status TEXT NOT NULL,
			checksum TEXT
		);`,
		`CREATE TABLE IF NOT EXISTS parts (
			upload_id TEXT NOT NULL,
			part_no INTEGER NOT NULL,
			size INTEGER NOT NULL,
			stored_size INTEGER NOT NULL DEFAULT 0,
			encoding TEXT NOT NULL DEFAULT 'raw',
			checksum TEXT,
			path TEXT NOT NULL,
			PRIMARY KEY (upload_id, part_no),
			FOREIGN KEY (upload_id) REFERENCES uploads(id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_uploads_expires ON uploads(expires_at);`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	// Upgrade databases created before expiry choice / activity tracking.
	if err := ensureColumn(db, "uploads", "expiry_days", "INTEGER NOT NULL DEFAULT 7"); err != nil {
		return err
	}
	if err := ensureColumn(db, "uploads", "updated_at", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// Upgrade part rows created before storage encoding was tracked: legacy
	// parts are stored raw and occupy exactly their logical size on disk.
	if err := ensureColumn(db, "parts", "stored_size", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(db, "parts", "encoding", "TEXT NOT NULL DEFAULT 'raw'"); err != nil {
		return err
	}
	db.Exec(`UPDATE uploads SET expiry_days=7 WHERE expiry_days NOT IN (1,3,7)`)
	db.Exec(`UPDATE uploads SET updated_at=created_at WHERE updated_at=0`)
	db.Exec(`UPDATE parts SET stored_size=size WHERE stored_size<=0`)
	db.Exec(`UPDATE parts SET encoding='raw' WHERE encoding IS NULL OR encoding=''`)
	return nil
}

func ensureColumn(db *sql.DB, table, column, decl string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) BlobDir(id string) string { return filepath.Join(s.dir, "blobs", id) }

func (s *Store) NewID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Store) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Store) CreateUpload(name string, size int64, mime string, expiryDays int) (*Upload, error) {
	return s.CreateUploadWithID(s.NewID(), name, size, mime, expiryDays)
}

func (s *Store) CreateUploadWithID(id, name string, size int64, mime string, expiryDays int) (*Upload, error) {
	return s.CreateUploadWithMode(id, name, size, mime, expiryDays, "off")
}

func (s *Store) CreateUploadWithMode(id, name string, size int64, mime string, expiryDays int, mode string) (*Upload, error) {
	if !ValidExpiryDays(expiryDays) {
		return nil, ErrInvalidExpiry
	}
	now := s.clock().Unix()
	var expires int64
	if s.short > 0 {
		expires = now + int64(s.short)
	} else {
		expires = now + int64(expiryDays)*24*3600
	}
	u := &Upload{
		ID:              id,
		Name:            name,
		Size:            size,
		MIME:            mime,
		CreatedAt:       now,
		ExpiresAt:       expires,
		ExpiryDays:      expiryDays,
		UpdatedAt:       now,
		Status:          "uploading",
		CompressionMode: mode,
	}
	_, err := s.db.Exec(`INSERT INTO uploads
		(id,name,size,mime,created_at,expires_at,expiry_days,updated_at,status,compression_mode)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		u.ID, u.Name, u.Size, u.MIME, u.CreatedAt, u.ExpiresAt, u.ExpiryDays, u.UpdatedAt, u.Status, mode)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.BlobDir(id), 0755); err != nil {
		return nil, err
	}
	return u, nil
}

const uploadColumns = `id,name,size,mime,created_at,expires_at,expiry_days,updated_at,download_count,download_limit,status,checksum,compression_mode`

func scanUpload(scan func(...any) error) (*Upload, error) {
	u := &Upload{}
	var checksum sql.NullString
	if err := scan(&u.ID, &u.Name, &u.Size, &u.MIME, &u.CreatedAt, &u.ExpiresAt,
		&u.ExpiryDays, &u.UpdatedAt, &u.DownloadCount, &u.DownloadLimit, &u.Status, &checksum, &u.CompressionMode); err != nil {
		return nil, err
	}
	if checksum.Valid {
		u.Checksum = checksum.String
	}
	return u, nil
}

func (s *Store) GetUpload(id string) (*Upload, error) {
	row := s.db.QueryRow(`SELECT `+uploadColumns+` FROM uploads WHERE id=?`, id)
	return scanUpload(row.Scan)
}

func (s *Store) IsExpired(u *Upload) bool {
	return s.clock().Unix() > u.ExpiresAt
}

func (s *Store) ReceivedParts(id string) ([]int, error) {
	rows, err := s.db.Query(`SELECT part_no FROM parts WHERE upload_id=? ORDER BY part_no`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) ReceivedBytes(id string) int64 {
	var n int64
	s.db.QueryRow(`SELECT COALESCE(SUM(size),0) FROM parts WHERE upload_id=?`, id).Scan(&n)
	return n
}

func (s *Store) TotalParts(size int64, chunk int) int {
	if size <= 0 {
		return 1
	}
	n := int((size + int64(chunk) - 1) / int64(chunk))
	if n < 1 {
		n = 1
	}
	return n
}

func (s *Store) TouchUpload(id string) {
	s.db.Exec(`UPDATE uploads SET updated_at=? WHERE id=?`, s.clock().Unix(), id)
}

// AddPart records a part stored verbatim (encoding "raw").
func (s *Store) AddPart(uploadID string, partNo int, size int64, checksum, path string) error {
	return s.AddEncodedPart(uploadID, partNo, size, size, EncodingRaw, checksum, path)
}

// AddEncodedPart records a part whose on-disk form differs from its logical
// size. storedSize is the number of bytes written to path; encoding names the
// transform applied ("raw" when none). Empty encoding and non-positive
// storedSize fall back to raw semantics so older callers stay correct.
func (s *Store) AddEncodedPart(uploadID string, partNo int, size, storedSize int64, encoding, checksum, path string) error {
	if encoding == "" {
		encoding = EncodingRaw
	}
	if storedSize <= 0 {
		storedSize = size
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO parts (upload_id,part_no,size,stored_size,encoding,checksum,path) VALUES (?,?,?,?,?,?,?)`,
		uploadID, partNo, size, storedSize, encoding, checksum, path); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE uploads SET updated_at=? WHERE id=?`, s.clock().Unix(), uploadID); err != nil {
		return err
	}
	return tx.Commit()
}

const partColumns = `upload_id,part_no,size,stored_size,encoding,checksum,path`

// scanPart reads one parts row, normalizing legacy/raw defaults.
func scanPart(scan func(...any) error) (*Part, error) {
	p := &Part{}
	var checksum sql.NullString
	var storedSize sql.NullInt64
	var encoding sql.NullString
	if err := scan(&p.UploadID, &p.PartNo, &p.Size, &storedSize, &encoding, &checksum, &p.Path); err != nil {
		return nil, err
	}
	p.StoredSize = p.Size
	if storedSize.Valid && storedSize.Int64 > 0 {
		p.StoredSize = storedSize.Int64
	}
	p.Encoding = EncodingRaw
	if encoding.Valid && encoding.String != "" {
		p.Encoding = encoding.String
	}
	if checksum.Valid {
		p.Checksum = checksum.String
	}
	return p, nil
}

func (s *Store) GetPart(uploadID string, partNo int) (*Part, error) {
	row := s.db.QueryRow(`SELECT `+partColumns+` FROM parts WHERE upload_id=? AND part_no=?`, uploadID, partNo)
	return scanPart(row.Scan)
}

func (s *Store) ListParts(uploadID string) ([]Part, error) {
	rows, err := s.db.Query(`SELECT `+partColumns+` FROM parts WHERE upload_id=? ORDER BY part_no`, uploadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Part
	for rows.Next() {
		p, err := scanPart(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) CompleteUpload(id, checksum string) error {
	_, err := s.db.Exec(`UPDATE uploads SET status='ready', checksum=?, updated_at=? WHERE id=?`,
		checksum, s.clock().Unix(), id)
	return err
}

func (s *Store) IncrementDownload(id string) error {
	res, err := s.db.Exec(`UPDATE uploads SET download_count=download_count+1
		WHERE id=? AND (download_limit=0 OR download_count < download_limit)`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDownloadLimit
	}
	return nil
}

func (s *Store) uploadBytes(id string) int64 {
	var n int64
	s.db.QueryRow(`SELECT COALESCE(SUM(stored_size),0) FROM parts WHERE upload_id=?`, id).Scan(&n)
	return n
}

func (s *Store) DeleteUpload(id string) error {
	s.db.Exec(`DELETE FROM parts WHERE upload_id=?`, id)
	s.db.Exec(`DELETE FROM uploads WHERE id=?`, id)
	return os.RemoveAll(s.BlobDir(id))
}

// EnsureFreeSpace rejects an upload unless size + reserve fits on disk.
func (s *Store) EnsureFreeSpace(size int64) error {
	if s.diskFree == nil || size <= 0 {
		return nil
	}
	free, err := s.diskFree(s.dir)
	if err != nil {
		return nil // cannot determine; do not block a legitimate upload
	}
	need := size + FreeSpaceReserve
	if free < need {
		return fmt.Errorf("not enough free disk space: need %.1f MB, have %.1f MB",
			float64(need)/(1024*1024), float64(free)/(1024*1024))
	}
	return nil
}

// Cleanup removes expired transfers, stale incomplete uploads, and files with
// no matching metadata. now is injected so tests can control time.
func (s *Store) Cleanup(now time.Time) (CleanupResult, error) {
	var res CleanupResult

	expired, err := s.ids(`SELECT id FROM uploads WHERE expires_at < ?`, now.Unix())
	if err != nil {
		return res, err
	}
	for _, id := range expired {
		res.BytesFreed += s.uploadBytes(id)
		if err := s.DeleteUpload(id); err == nil {
			res.Expired++
		}
	}

	cutoff := now.Add(-StaleUploadAge).Unix()
	stale, err := s.ids(`SELECT id FROM uploads
		WHERE status='uploading'
		  AND CASE WHEN updated_at > 0 THEN updated_at ELSE created_at END < ?`, cutoff)
	if err != nil {
		return res, err
	}
	for _, id := range stale {
		res.BytesFreed += s.uploadBytes(id)
		if err := s.DeleteUpload(id); err == nil {
			res.Stale++
		}
	}

	s.cleanupOrphans(now, &res)
	return res, nil
}

func (s *Store) ids(q string, args ...any) ([]string, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func skipOrphanName(name string) bool {
	return name == "lost+found" || strings.HasPrefix(name, ".")
}

// isUploadID recognizes the 22-character IDs created by NewID. Anything else
// in the blob folder is not ours to delete.
func isUploadID(name string) bool {
	b, err := base64.RawURLEncoding.DecodeString(name)
	return err == nil && len(b) == 16
}

func isPartFile(name string) bool {
	return strings.HasPrefix(name, "part-")
}

func (s *Store) cleanupOrphans(now time.Time, res *CleanupResult) {
	blobRoot := filepath.Join(s.dir, "blobs")

	knownUploads := map[string]bool{}
	if rows, err := s.db.Query(`SELECT id FROM uploads`); err == nil {
		for rows.Next() {
			var id string
			rows.Scan(&id)
			knownUploads[id] = true
		}
		rows.Close()
	}

	knownParts := map[string]bool{}
	if rows, err := s.db.Query(`SELECT path FROM parts`); err == nil {
		for rows.Next() {
			var p string
			rows.Scan(&p)
			knownParts[normalizedPartPath(p)] = true
		}
		rows.Close()
	}

	entries, err := os.ReadDir(blobRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		// Never touch unknown top-level data files, lost+found, or dotfiles.
		if skipOrphanName(name) {
			continue
		}
		if !e.IsDir() {
			continue // unknown file directly in blobs: not created by us
		}
		if !isUploadID(name) {
			continue // directory name is not one of our upload IDs
		}
		full := filepath.Join(blobRoot, name)
		if !knownUploads[name] {
			// The upload may have been created after the initial query.
			if _, err := s.GetUpload(name); !errors.Is(err, sql.ErrNoRows) {
				continue
			}
			filepath.WalkDir(full, func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if info, ierr := d.Info(); ierr == nil {
						res.Orphans++
						res.BytesFreed += info.Size()
					}
				}
				return nil
			})
			os.RemoveAll(full)
			continue
		}
		files, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		for _, f := range files {
			if !isPartFile(f.Name()) {
				continue // only files the app creates in an upload dir
			}
			fp := filepath.Join(full, f.Name())
			info, ierr := f.Info()
			if ierr != nil {
				continue
			}
			// A freshly renamed part may not yet be in the metadata snapshot.
			// Apply the same grace period as for in-flight temporary files.
			if now.Sub(info.ModTime()) <= time.Hour {
				continue
			}
			if strings.HasSuffix(f.Name(), ".tmp") || !knownParts[normalizedPartPath(fp)] {
				res.Orphans++
				res.BytesFreed += info.Size()
				os.Remove(fp)
			}
		}
	}
}

func normalizedPartPath(p string) string {
	// Normalize separators used by either OS without making assumptions about
	// an absolute path copied to another host.
	return filepath.Clean(filepath.FromSlash(strings.ReplaceAll(p, "\\", "/")))
}

func (s *Store) ListUploads() ([]Upload, error) {
	rows, err := s.db.Query(`SELECT ` + uploadColumns + ` FROM uploads ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Upload
	for rows.Next() {
		u, err := scanUpload(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) Exec(q string, args ...any) {
	s.db.Exec(q, args...)
}
