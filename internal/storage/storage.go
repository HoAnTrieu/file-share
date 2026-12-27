package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	StaleUploadAge   = 24 * time.Hour
	CleanupInterval  = 30 * time.Minute
	FreeSpaceReserve = int64(200 * 1024 * 1024)
	schemaVersion    = "rc5-e2ee-v1"
)

var ErrInvalidExpiry = errors.New("expiryDays must be 1, 3 or 7")
var ErrDownloadLimit = errors.New("download limit reached")
var ErrStorageBudget = errors.New("storage budget or free-space admission denied")

func ValidExpiryDays(d int) bool { return d == 1 || d == 3 || d == 7 }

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
	blobs    *os.Root
	short    int
	now      func() time.Time
	diskFree func(string) (int64, error)

	reserveMu   sync.Mutex
	reserved    int64
	budgetMu    sync.Mutex
	maxStorage  int64
	budgetChunk int64
}

// SetMaxStorageBytes enables durable transfer admission when limit is positive.
func (s *Store) SetMaxStorageBytes(limit int64) {
	s.budgetMu.Lock()
	s.maxStorage = limit
	s.budgetMu.Unlock()
}
func (s *Store) SetAdmissionConfig(limit, chunk int64) {
	s.budgetMu.Lock()
	s.maxStorage, s.budgetChunk = limit, chunk
	s.budgetMu.Unlock()
}

func (s *Store) checkStorageBudget(add int64, chunk int64) error {
	if s.maxStorage <= 0 {
		return nil
	}
	var used int64
	if chunk <= 0 {
		chunk = 4 * 1024 * 1024
	}
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(CASE WHEN status='uploading' THEN count * (? + ?) + ? ELSE size + manifest_size END),0) FROM transfers`, chunk, int64(GzipOverhead+EncryptionOverhead), int64(MaxManifestSize)).Scan(&used); err != nil {
		return err
	}
	if used < 0 || add < 0 || used > s.maxStorage || add > s.maxStorage-used {
		return fmt.Errorf("%w: storage budget exceeded", ErrStorageBudget)
	}
	return nil
}

func (s *Store) admitTransferLocked(count int, chunk int64) error {
	if s.maxStorage <= 0 {
		return nil
	}
	overhead := int64(GzipOverhead + EncryptionOverhead)
	if count < 1 || chunk <= 0 || chunk > (1<<63-1)-overhead {
		return fmt.Errorf("%w: invalid or overflowing commitment", ErrStorageBudget)
	}
	perPart := chunk + overhead
	if int64(count) > ((1<<63-1)-int64(MaxManifestSize))/perPart {
		return fmt.Errorf("%w: commitment overflow", ErrStorageBudget)
	}
	add := int64(count)*perPart + int64(MaxManifestSize)
	if err := s.checkStorageBudget(add, chunk); err != nil {
		return err
	}
	if err := s.ensureFreeSpaceWithAdmission(add, chunk); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageBudget, err)
	}
	return nil
}

func (s *Store) AdmitTransfer(count int, chunk int64) error {
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	return s.admitTransferLocked(count, chunk)
}

func (s *Store) ensureFreeSpaceWithAdmission(size, chunk int64) error {
	if size <= 0 || s.diskFree == nil {
		return nil
	}
	free, err := s.diskFree(s.dir)
	if err != nil {
		return nil
	}
	s.reserveMu.Lock()
	reserved := s.reserved
	s.reserveMu.Unlock()
	var committed int64
	perPart := chunk + int64(GzipOverhead+EncryptionOverhead)
	if perPart <= 0 {
		return fmt.Errorf("%w: commitment overflow", ErrStorageBudget)
	}
	err = s.db.QueryRow(`SELECT COALESCE(SUM(count * (? + ?) + ?),0) FROM transfers WHERE status='uploading'`, chunk, int64(GzipOverhead+EncryptionOverhead), int64(MaxManifestSize)).Scan(&committed)
	if err != nil {
		return err
	}
	if committed < 0 || size > (1<<63-1)-FreeSpaceReserve || committed > (1<<63-1)-size-FreeSpaceReserve || reserved > (1<<63-1)-size-FreeSpaceReserve-committed {
		return fmt.Errorf("%w: free-space requirement overflow", ErrStorageBudget)
	}
	need := size + committed + FreeSpaceReserve + reserved
	if free < need {
		return fmt.Errorf("%w: not enough free disk space: need %.1f MB, have %.1f MB", ErrStorageBudget, float64(need)/(1024*1024), float64(free)/(1024*1024))
	}
	return nil
}

func Open(dataDir string, shortExpiry int) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "meta.sqlite")
	// Inspect any existing database read-only before creating sidecar files,
	// blobs, or enabling WAL. rc.4 volumes must never be modified or upgraded.
	if err := checkSchema(dbPath); err != nil {
		return nil, err
	}
	// dataDir is trusted application storage; derive a bounded os.Root for the
	// blobs tree and verify the parent/child components are real directories.
	base, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	info, lerr := base.Lstat("blobs")
	if errors.Is(lerr, os.ErrNotExist) {
		if err := base.Mkdir("blobs", 0755); err != nil {
			base.Close()
			return nil, err
		}
	} else if lerr != nil {
		base.Close()
		return nil, lerr
	} else if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		base.Close()
		return nil, errors.New("blob directory is not a safe directory")
	}
	blobRoot, err := base.OpenRoot("blobs")
	base.Close()
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		blobRoot.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		blobRoot.Close()
		return nil, err
	}
	return &Store{
		db:       db,
		dir:      dataDir,
		blobs:    blobRoot,
		short:    shortExpiry,
		now:      time.Now,
		diskFree: diskFreeBytes,
	}, nil
}

// checkSchema verifies that an existing metadata database belongs to rc.5.
// Older databases (including rc.4 plaintext uploads) are rejected before any
// write, WAL creation, or migration.
func checkSchema(path string) error {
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
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables); err != nil {
		return fmt.Errorf("checking upload schema: %w", err)
	}
	if tables == 0 {
		return nil
	}
	var hasMeta int
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='schema_meta')`).Scan(&hasMeta); err != nil {
		return fmt.Errorf("checking upload schema: %w", err)
	}
	if hasMeta == 0 {
		return errors.New("incompatible upload database: use a fresh data directory for rc.5; keep the old volume separate")
	}
	var version string
	err = db.QueryRow(`SELECT value FROM schema_meta WHERE key='schema'`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) || err == nil && version != schemaVersion {
		return errors.New("incompatible upload database: use a fresh data directory for rc.5; keep the old volume separate")
	}
	if err != nil {
		return fmt.Errorf("checking upload schema: %w", err)
	}
	return nil
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS schema_meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`INSERT OR IGNORE INTO schema_meta (key,value) VALUES ('schema','` + schemaVersion + `');`,
		`CREATE TABLE IF NOT EXISTS transfers (
			id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL,
			compression_mode TEXT NOT NULL,
			count INTEGER NOT NULL,
			expiry_days INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			status TEXT NOT NULL,
			manifest BLOB,
			manifest_size INTEGER NOT NULL DEFAULT 0,
			size INTEGER NOT NULL DEFAULT 0,
			etag TEXT,
			download_count INTEGER NOT NULL DEFAULT 0,
			download_limit INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS transfer_parts (
			transfer_id TEXT NOT NULL,
			part_no INTEGER NOT NULL,
			stored_size INTEGER NOT NULL,
			sha256 TEXT NOT NULL,
			path TEXT NOT NULL,
			PRIMARY KEY (transfer_id, part_no),
			FOREIGN KEY (transfer_id) REFERENCES transfers(id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_transfers_expires ON transfers(expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_transfers_status_updated ON transfers(status, updated_at);`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error {
	var err error
	if s.blobs != nil {
		err = s.blobs.Close()
		s.blobs = nil
	}
	if derr := s.db.Close(); err == nil {
		err = derr
	}
	return err
}

// blobDir builds a path string only. For filesystem operations use the
// store's rooted methods; this string provides no confinement or validation.
func (s *Store) blobDir(id string) string { return filepath.Join(s.dir, "blobs", id) }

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

// EnsureFreeSpace rejects a request unless size + reserve + active write
// reservations fit on disk.
func (s *Store) EnsureFreeSpace(size int64) error {
	if size <= 0 {
		return nil
	}
	s.reserveMu.Lock()
	reserved := s.reserved
	s.reserveMu.Unlock()
	if s.diskFree == nil {
		return nil
	}
	free, err := s.diskFree(s.dir)
	if err != nil {
		return nil // cannot determine; actual write errors are handled by caller
	}
	need := size + FreeSpaceReserve + reserved
	if size > need || free < need { // overflow guard
		return fmt.Errorf("not enough free disk space: need %.1f MB, have %.1f MB",
			float64(need)/(1024*1024), float64(free)/(1024*1024))
	}
	return nil
}

// ReserveWrite reserves space for one in-flight part body, subtracting other
// concurrent reservations and keeping FreeSpaceReserve free.
func (s *Store) ReserveWrite(size int64) (func(), error) {
	if size <= 0 {
		return func() {}, nil
	}
	s.reserveMu.Lock()
	defer s.reserveMu.Unlock()
	if s.diskFree != nil {
		free, err := s.diskFree(s.dir)
		if err == nil {
			need := size + FreeSpaceReserve + s.reserved
			if size > need || free < need {
				return nil, fmt.Errorf("not enough free disk space: need %.1f MB, have %.1f MB",
					float64(need)/(1024*1024), float64(free)/(1024*1024))
			}
		}
	}
	s.reserved += size
	var once sync.Once
	release := func() {
		once.Do(func() {
			s.reserveMu.Lock()
			s.reserved -= size
			s.reserveMu.Unlock()
		})
	}
	return release, nil
}

// Cleanup removes expired transfers, stale incomplete uploads, and files with
// no matching metadata. now is injected so tests can control time.
func (s *Store) Cleanup(now time.Time) (CleanupResult, error) {
	return s.CleanupWithLock(now, nil)
}

// CleanupWithLock arbitrates each transfer deletion with commit using the
// caller's per-transfer lock (GET, PUT, Complete, cleanup). The row is
// rechecked after acquiring the lock so a completed or refreshed transfer is
// never removed based on stale query results.
func (s *Store) CleanupWithLock(now time.Time, lock func(id string) func()) (CleanupResult, error) {
	var res CleanupResult
	unlockFor := func(id string) func() {
		if lock == nil {
			return func() {}
		}
		return lock(id)
	}

	expired, err := s.ids(`SELECT id FROM transfers WHERE expires_at < ?`, now.Unix())
	if err != nil {
		return res, err
	}
	for _, id := range expired {
		unlock := unlockFor(id)
		t, gerr := s.GetTransfer(id)
		if gerr == nil && t.ExpiresAt < now.Unix() {
			res.BytesFreed += s.transferBytes(id)
			if err := s.DeleteTransfer(id); err == nil {
				res.Expired++
			}
		}
		unlock()
	}

	cutoff := now.Add(-StaleUploadAge).Unix()
	stale, err := s.ids(`SELECT id FROM transfers
		WHERE status='uploading'
		  AND CASE WHEN updated_at > 0 THEN updated_at ELSE created_at END < ?`, cutoff)
	if err != nil {
		return res, err
	}
	for _, id := range stale {
		unlock := unlockFor(id)
		t, gerr := s.GetTransfer(id)
		if gerr == nil && t.Status == "uploading" {
			updated := t.UpdatedAt
			if updated <= 0 {
				updated = t.CreatedAt
			}
			if updated < cutoff {
				res.BytesFreed += s.transferBytes(id)
				if err := s.DeleteTransfer(id); err == nil {
					res.Stale++
				}
			}
		}
		unlock()
	}

	if err := s.cleanupOrphans(now, &res, unlockFor); err != nil {
		return res, err
	}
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

func (s *Store) transferBytes(id string) int64 {
	var n int64
	s.db.QueryRow(`SELECT COALESCE(SUM(stored_size),0) FROM transfer_parts WHERE transfer_id=?`, id).Scan(&n)
	var m int64
	s.db.QueryRow(`SELECT COALESCE(manifest_size,0) FROM transfers WHERE id=?`, id).Scan(&m)
	return n + m
}

func skipOrphanName(name string) bool {
	return name == "lost+found" || strings.HasPrefix(name, ".")
}

// isTransferID recognizes the 22-character IDs created by NewID. Anything
// else in the blob folder is not ours to delete.
func isTransferID(name string) bool {
	b, err := base64.RawURLEncoding.DecodeString(name)
	return err == nil && len(b) == 16
}

func isPartFile(name string) bool {
	return strings.HasPrefix(name, "part-")
}

// loadOrphanSnapshot reads the metadata used by orphan cleanup. Any Query,
// Scan, rows.Err, or Close error aborts orphan cleanup: a partial snapshot must
// never make valid committed parts look unreferenced.
func (s *Store) loadOrphanSnapshot() (map[string]bool, map[string]bool, error) {
	knownTransfers := map[string]bool{}
	rows, err := s.db.Query(`SELECT id FROM transfers`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, err
		}
		knownTransfers[id] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}

	knownParts := map[string]bool{}
	rows, err = s.db.Query(`SELECT path FROM transfer_parts`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, nil, err
		}
		knownParts[normalizedPartPath(p)] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	return knownTransfers, knownParts, nil
}

func (s *Store) rootDirEntries(name string) ([]os.DirEntry, error) {
	if s.blobs == nil {
		return nil, errors.New("blob root is closed")
	}
	info, err := s.blobs.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("%w: unsafe directory %s", ErrCorrupt, name)
	}
	f, err := s.blobs.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.IsDir() {
		return nil, fmt.Errorf("%w: not a directory", ErrCorrupt)
	}
	return f.ReadDir(-1)
}

func (s *Store) rootTreeStats(name string) (int, int64, error) {
	info, err := s.blobs.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return 1, info.Size(), nil
	}
	entries, err := s.rootDirEntries(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	count, size := 0, int64(0)
	for _, e := range entries {
		c, b, werr := s.rootTreeStats(filepath.Join(name, e.Name()))
		if werr != nil {
			return 0, 0, werr
		}
		count += c
		size += b
	}
	return count, size, nil
}

// partReferenced rechecks SQLite for a committed part immediately before
// deleting an unreferenced-looking blob (after the per-transfer lock).
func (s *Store) partReferenced(transferID, rel string) (bool, error) {
	full := filepath.Join(s.dir, "blobs", rel)
	var exists int
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM transfer_parts WHERE transfer_id=? AND path=?)`,
		transferID, full).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}

// cleanupOrphans uses the bounded blob root for every directory listing,
// stat, and removal so a swapped path/symlink cannot redirect the janitor.
func (s *Store) cleanupOrphans(now time.Time, res *CleanupResult, lockFor func(string) func()) error {
	knownTransfers, knownParts, err := s.loadOrphanSnapshot()
	if err != nil {
		return err
	}
	entries, err := s.rootDirEntries(".")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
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
		if !isTransferID(name) {
			continue // directory name is not one of our transfer IDs
		}
		if !knownTransfers[name] {
			// The transfer may have been created after the initial query.
			unlock := lockFor(name)
			_, gerr := s.GetTransfer(name)
			if gerr != nil && !errors.Is(gerr, ErrNotFound) {
				unlock()
				return gerr
			}
			if gerr == nil {
				unlock()
				continue
			}
			count, bytes, serr := s.rootTreeStats(name)
			if serr != nil {
				unlock()
				if errors.Is(serr, os.ErrNotExist) {
					continue
				}
				return serr
			}
			if rerr := s.blobs.RemoveAll(name); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				unlock()
				return rerr
			}
			res.Orphans += count
			res.BytesFreed += bytes
			unlock()
			continue
		}
		files, err := s.rootDirEntries(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			continue // unsafe/replaced directory: never follow it
		}
		for _, f := range files {
			if !isPartFile(f.Name()) {
				continue // only files the app creates in a transfer dir
			}
			rel := filepath.Join(name, f.Name())
			fp := filepath.Join(s.dir, "blobs", rel)
			// Consult the validated snapshot first; recheck stale candidates
			// under the per-transfer lock and against fresh DB metadata.
			if !strings.HasSuffix(f.Name(), ".tmp") && knownParts[normalizedPartPath(fp)] {
				continue
			}
			unlock := lockFor(name)
			info, ierr := s.blobs.Lstat(rel)
			if ierr != nil {
				unlock()
				if errors.Is(ierr, os.ErrNotExist) {
					continue
				}
				continue
			}
			if info.IsDir() {
				unlock()
				continue
			}
			// A freshly renamed part may not yet be in the metadata snapshot.
			// Recheck the grace period after taking the lock as well.
			if now.Sub(info.ModTime()) <= time.Hour {
				unlock()
				continue
			}
			if !strings.HasSuffix(f.Name(), ".tmp") {
				referenced, rerr := s.partReferenced(name, rel)
				if rerr != nil {
					unlock()
					return rerr
				}
				if referenced {
					unlock()
					continue
				}
			}
			if rerr := s.blobs.Remove(rel); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				unlock()
				return rerr
			}
			res.Orphans++
			res.BytesFreed += info.Size()
			unlock()
		}
	}
	return nil
}

func normalizedPartPath(p string) string {
	return filepath.Clean(filepath.FromSlash(strings.ReplaceAll(p, "\\", "/")))
}
