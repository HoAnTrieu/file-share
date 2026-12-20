package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	E2EEVersion = "e2ee-v1"
	MaxParts    = 2560
	// MinRecordSize is flag(1) + IV(12) + minimum payload(1) + tag(16).
	MinRecordSize = 30
	// GzipOverhead is the maximum gzip framing expansion tolerated per part.
	GzipOverhead = 64 * 1024
	// EncryptionOverhead is IV(12) + tag(16) + flag(1).
	EncryptionOverhead = 29
	// MaxManifestSize is the maximum Complete body (encrypted manifest).
	MaxManifestSize = 512 * 1024
)

var (
	ErrNotFound     = errors.New("transfer not found")
	ErrConflict     = errors.New("transfer conflict")
	ErrCorrupt      = errors.New("transfer is corrupt or incomplete")
	ErrNotReady     = errors.New("transfer not ready")
	ErrInvalidCount = errors.New("count must be between 1 and 2560")
)

type Transfer struct {
	ID              string
	TokenHash       string
	CompressionMode string
	Count           int
	ExpiryDays      int
	CreatedAt       int64
	UpdatedAt       int64
	ExpiresAt       int64
	Status          string
	Manifest        []byte
	ManifestSize    int64
	Size            int64 // total ciphertext bytes
	ETag            string
	DownloadCount   int64
	DownloadLimit   int64
}

type Part struct {
	TransferID string
	PartNo     int
	StoredSize int64
	SHA256     string
	Path       string
}

func ValidCount(n int) bool { return n >= 1 && n <= MaxParts }

func newWriteToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func normalizeCompressionMode(mode string) string {
	switch mode {
	case "auto", "force":
		return mode
	default:
		return "off"
	}
}

func (s *Store) CreateTransfer(count, expiryDays int, mode string) (*Transfer, string, error) {
	return s.CreateTransferWithID(s.NewID(), count, expiryDays, mode)
}

func (s *Store) CreateTransferWithID(id string, count, expiryDays int, mode string) (*Transfer, string, error) {
	if !ValidExpiryDays(expiryDays) {
		return nil, "", ErrInvalidExpiry
	}
	if !ValidCount(count) {
		return nil, "", ErrInvalidCount
	}
	if !isTransferID(id) {
		return nil, "", errors.New("invalid transfer id")
	}
	token, err := newWriteToken()
	if err != nil {
		return nil, "", err
	}
	now := s.clock().Unix()
	var expires int64
	if s.short > 0 {
		expires = now + int64(s.short)
	} else {
		expires = now + int64(expiryDays)*24*3600
	}
	mode = normalizeCompressionMode(mode)
	t := &Transfer{
		ID:              id,
		TokenHash:       hashToken(token),
		CompressionMode: mode,
		Count:           count,
		ExpiryDays:      expiryDays,
		CreatedAt:       now,
		UpdatedAt:       now,
		ExpiresAt:       expires,
		Status:          "uploading",
	}
	_, err = s.db.Exec(`INSERT INTO transfers
		(id,token_hash,compression_mode,count,expiry_days,created_at,updated_at,expires_at,status)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		t.ID, t.TokenHash, t.CompressionMode, t.Count, t.ExpiryDays,
		t.CreatedAt, t.UpdatedAt, t.ExpiresAt, t.Status)
	if err != nil {
		return nil, "", err
	}
	if err := s.ensureTransferDir(id); err != nil {
		s.db.Exec(`DELETE FROM transfers WHERE id=?`, id)
		return nil, "", err
	}
	return t, token, nil
}

const transferColumns = `id,token_hash,compression_mode,count,expiry_days,created_at,updated_at,expires_at,status,manifest,manifest_size,size,etag,download_count,download_limit`

func scanTransfer(scan func(...any) error) (*Transfer, error) {
	t := &Transfer{}
	var manifest []byte
	var manifestSize, size sql.NullInt64
	var etag sql.NullString
	if err := scan(&t.ID, &t.TokenHash, &t.CompressionMode, &t.Count, &t.ExpiryDays,
		&t.CreatedAt, &t.UpdatedAt, &t.ExpiresAt, &t.Status,
		&manifest, &manifestSize, &size, &etag, &t.DownloadCount, &t.DownloadLimit); err != nil {
		return nil, err
	}
	if manifest != nil {
		t.Manifest = append([]byte(nil), manifest...)
	}
	if manifestSize.Valid {
		t.ManifestSize = manifestSize.Int64
	}
	if size.Valid {
		t.Size = size.Int64
	}
	if etag.Valid {
		t.ETag = etag.String
	}
	return t, nil
}

func (s *Store) GetTransfer(id string) (*Transfer, error) {
	row := s.db.QueryRow(`SELECT `+transferColumns+` FROM transfers WHERE id=?`, id)
	t, err := scanTransfer(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// VerifyWriteToken compares the SHA-256 of the supplied write token with the
// stored hash in constant time.
func (s *Store) VerifyWriteToken(t *Transfer, token string) bool {
	if t == nil || token == "" || len(t.TokenHash) != 64 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(t.TokenHash)) == 1
}

func (s *Store) IsExpired(t *Transfer) bool {
	return s.clock().Unix() > t.ExpiresAt
}

func (s *Store) TouchTransfer(id string) error {
	_, err := s.db.Exec(`UPDATE transfers SET updated_at=? WHERE id=?`, s.clock().Unix(), id)
	return err
}

func (s *Store) ListParts(transferID string) ([]Part, error) {
	rows, err := s.db.Query(`SELECT transfer_id,part_no,stored_size,sha256,path
		FROM transfer_parts WHERE transfer_id=? ORDER BY part_no`, transferID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Part
	for rows.Next() {
		p := Part{}
		if err := rows.Scan(&p.TransferID, &p.PartNo, &p.StoredSize, &p.SHA256, &p.Path); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPart(transferID string, partNo int) (*Part, error) {
	p := &Part{}
	err := s.db.QueryRow(`SELECT transfer_id,part_no,stored_size,sha256,path
		FROM transfer_parts WHERE transfer_id=? AND part_no=?`, transferID, partNo).
		Scan(&p.TransferID, &p.PartNo, &p.StoredSize, &p.SHA256, &p.Path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// AddPart records an immutable ciphertext part. The caller must have synced
// and renamed the blob before committing this row. Only the canonical blob
// path for the transfer/part is accepted.
func (s *Store) AddPart(transferID string, partNo int, storedSize int64, sha256Hex, path string) error {
	if partNo < 1 || storedSize <= 0 || !isHex64(sha256Hex) || !isTransferID(transferID) ||
		path != s.PartPath(transferID, partNo) {
		return fmt.Errorf("%w: invalid part metadata", ErrCorrupt)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO transfer_parts (transfer_id,part_no,stored_size,sha256,path)
		VALUES (?,?,?,?,?)`, transferID, partNo, storedSize, sha256Hex, path); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE transfers SET updated_at=? WHERE id=?`, s.clock().Unix(), transferID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) StoredBytes(transferID string) int64 {
	var n int64
	s.db.QueryRow(`SELECT COALESCE(SUM(stored_size),0) FROM transfer_parts WHERE transfer_id=?`, transferID).Scan(&n)
	return n
}

// ReceivedBytes is kept as an alias for progress reporting/tests.
func (s *Store) ReceivedBytes(transferID string) int64 { return s.StoredBytes(transferID) }

// CompleteTransfer atomically persists the encrypted manifest, ciphertext
// total size and strong ETag together with the ready status.
func (s *Store) CompleteTransfer(id string, manifest []byte, totalSize int64, etag string) error {
	if len(manifest) == 0 || len(manifest) > MaxManifestSize || totalSize <= 0 || !isHex64(etag) {
		return ErrCorrupt
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE transfers
		SET status='ready', manifest=?, manifest_size=?, size=?, etag=?, updated_at=?
		WHERE id=? AND status='uploading'`,
		manifest, len(manifest), totalSize, etag, s.clock().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var status string
		err := tx.QueryRow(`SELECT status FROM transfers WHERE id=?`, id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return ErrConflict
	}
	return tx.Commit()
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func partFileName(partNo int) string { return fmt.Sprintf("part-%06d", partNo) }

func (s *Store) partRelPath(transferID string, partNo int) string {
	return filepath.Join(transferID, partFileName(partNo))
}

func (s *Store) ensureTransferDir(id string) error {
	if s.blobs == nil {
		return errors.New("blob root is closed")
	}
	if !isTransferID(id) {
		return fmt.Errorf("%w: invalid transfer id", ErrCorrupt)
	}
	info, err := s.blobs.Lstat(id)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: unsafe transfer directory", ErrCorrupt)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.blobs.Mkdir(id, 0755)
}

func (s *Store) checkTransferDir(id string) error {
	if s.blobs == nil {
		return errors.New("blob root is closed")
	}
	if !isTransferID(id) {
		return fmt.Errorf("%w: invalid transfer id", ErrCorrupt)
	}
	info, err := s.blobs.Lstat(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: transfer directory missing", ErrCorrupt)
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: unsafe transfer directory", ErrCorrupt)
	}
	return nil
}

// StatPart returns metadata for a canonical part blob without following a
// symlink or escaping the blobs root.
func (s *Store) StatPart(transferID string, partNo int) (os.FileInfo, error) {
	if err := s.checkTransferDir(transferID); err != nil {
		return nil, err
	}
	info, err := s.blobs.Lstat(s.partRelPath(transferID, partNo))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: part missing", ErrCorrupt)
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: unsafe part file", ErrCorrupt)
	}
	return info, nil
}

// OpenPart opens a canonical part blob through os.Root. It rejects symlinks and
// escapes, and verifies the opened file is the same regular file inspected by
// Lstat so a concurrent swap cannot redirect the read.
func (s *Store) OpenPart(transferID string, partNo int) (*os.File, error) {
	info, err := s.StatPart(transferID, partNo)
	if err != nil {
		return nil, err
	}
	f, err := s.blobs.Open(s.partRelPath(transferID, partNo))
	if err != nil {
		return nil, err
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || finfo.Size() != info.Size() || !os.SameFile(info, finfo) {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: part changed during open", ErrCorrupt)
	}
	return f, nil
}

// CreatePartTemp creates an exclusive temporary part file inside the verified
// transfer directory using the bounded blob root.
func (s *Store) CreatePartTemp(transferID string) (*os.File, string, error) {
	if err := s.checkTransferDir(transferID); err != nil {
		return nil, "", err
	}
	for i := 0; i < 10; i++ {
		var b [12]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, "", err
		}
		name := "part-" + hex.EncodeToString(b[:]) + ".tmp"
		rel := filepath.Join(transferID, name)
		f, err := s.blobs.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, rel, nil
	}
	return nil, "", errors.New("could not create temporary part file")
}

func (s *Store) validTempRel(transferID, rel string) bool {
	if s.blobs == nil || !isTransferID(transferID) || rel == "" || filepath.IsAbs(rel) {
		return false
	}
	if filepath.Clean(rel) != rel {
		return false
	}
	dir, base := filepath.Split(rel)
	if filepath.Clean(dir) != transferID || strings.ContainsAny(base, `/\`) {
		return false
	}
	return strings.HasPrefix(base, "part-") && strings.HasSuffix(base, ".tmp")
}

// RemovePartTemp removes a store-created temporary part file through the root.
func (s *Store) RemovePartTemp(tempRel string) error {
	id := filepath.Dir(tempRel)
	if !s.validTempRel(id, tempRel) {
		return fmt.Errorf("%w: invalid temporary part path", ErrCorrupt)
	}
	err := s.blobs.Remove(tempRel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// CommitPartTemp atomically publishes a temporary part to its canonical leaf,
// refusing to replace a symlink or non-regular destination.
func (s *Store) CommitPartTemp(transferID, tempRel string, partNo int) error {
	if err := s.checkTransferDir(transferID); err != nil {
		return err
	}
	if !s.validTempRel(transferID, tempRel) {
		return fmt.Errorf("%w: invalid temporary part path", ErrCorrupt)
	}
	finalRel := s.partRelPath(transferID, partNo)
	if info, err := s.blobs.Lstat(finalRel); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: unsafe part destination", ErrCorrupt)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Go 1.24's os.Root has no Rename method. Parent and destination leaves
	// were checked through the root immediately above; the paths are canonical
	// relative paths under the trusted blob directory.
	if err := s.checkTransferDir(transferID); err != nil {
		return err
	}
	if err := os.Rename(s.blobAbsPath(tempRel), s.blobAbsPath(finalRel)); err != nil {
		return err
	}
	if d, err := s.blobs.Open(transferID); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func (s *Store) blobAbsPath(rel string) string {
	return filepath.Join(s.dir, "blobs", rel)
}

// RemovePart removes a canonical part blob during rollback.
func (s *Store) RemovePart(transferID string, partNo int) error {
	if s.blobs == nil || !isTransferID(transferID) {
		return fmt.Errorf("%w: invalid transfer id", ErrCorrupt)
	}
	err := s.blobs.Remove(s.partRelPath(transferID, partNo))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ValidateReady checks that a ready transfer has a manifest, a strong ETag,
// sequential part metadata, and canonical blobs on disk with the recorded byte
// lengths and no symlink traversal. It never infers ready state from blobs
// alone. Per-part ciphertext hashes are verified once at Complete; ValidateReady
// and GET intentionally check sizes/metadata only to avoid re-hashing every
// blob on each metadata or stream request (the client verifies hashes/ETag).
func (s *Store) ValidateReady(id string) (*Transfer, []Part, error) {
	t, err := s.GetTransfer(id)
	if err != nil {
		return nil, nil, err
	}
	if t.Status != "ready" {
		return t, nil, ErrNotReady
	}
	if t.ManifestSize <= 0 || t.ManifestSize > MaxManifestSize ||
		int64(len(t.Manifest)) != t.ManifestSize {
		return t, nil, ErrCorrupt
	}
	if !isHex64(t.ETag) || t.Size < int64(t.Count)*MinRecordSize {
		return t, nil, ErrCorrupt
	}
	parts, err := s.ListParts(id)
	if err != nil {
		return t, nil, err
	}
	if len(parts) != t.Count {
		return t, nil, ErrCorrupt
	}
	var total int64
	for i, p := range parts {
		if p.PartNo != i+1 || p.StoredSize < MinRecordSize || !isHex64(p.SHA256) {
			return t, nil, ErrCorrupt
		}
		if p.Path != s.PartPath(id, p.PartNo) {
			return t, nil, ErrCorrupt
		}
		info, serr := s.StatPart(id, p.PartNo)
		if serr != nil || info.Size() != p.StoredSize {
			return t, nil, ErrCorrupt
		}
		total += p.StoredSize
		if total < 0 {
			return t, nil, ErrCorrupt
		}
	}
	if total != t.Size {
		return t, nil, ErrCorrupt
	}
	return t, parts, nil
}

func (s *Store) IncrementDownload(id string) error {
	res, err := s.db.Exec(`UPDATE transfers SET download_count=download_count+1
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

func (s *Store) DeleteTransfer(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM transfer_parts WHERE transfer_id=?`, id); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`DELETE FROM transfers WHERE id=?`, id); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.removeTransferDir(id)
}

func (s *Store) removeTransferDir(id string) error {
	if s.blobs == nil || !isTransferID(id) {
		return nil
	}
	info, err := s.blobs.Lstat(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return s.blobs.Remove(id)
	}
	// Go 1.24's os.Root has no RemoveAll; walk through Root.FS and remove every
	// entry via Root.Remove so symlinks or replaced paths cannot escape.
	var files, dirs []string
	err = fs.WalkDir(s.blobs.FS(), id, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if d.IsDir() {
			dirs = append(dirs, filepath.FromSlash(p))
		} else {
			files = append(files, filepath.FromSlash(p))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range files {
		if rerr := s.blobs.Remove(p); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return rerr
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if rerr := s.blobs.Remove(dirs[i]); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return rerr
		}
	}
	return nil
}

const (
	DefaultTransferListLimit = 100
	MaxTransferListLimit     = 200
)

// transferMetaColumns excludes the encrypted manifest BLOB and token hash so
// metadata listings never load or retain transfer secrets/large payloads.
const transferMetaColumns = `id,compression_mode,count,expiry_days,created_at,updated_at,expires_at,status,manifest_size,size,etag,download_count,download_limit`

// TransferSummary is the metadata-only projection used by bounded admin
// listings. It deliberately omits Manifest and TokenHash.
type TransferSummary struct {
	ID              string
	CompressionMode string
	Count           int
	ExpiryDays      int
	CreatedAt       int64
	UpdatedAt       int64
	ExpiresAt       int64
	Status          string
	ManifestSize    int64
	Size            int64
	ETag            string
	DownloadCount   int64
	DownloadLimit   int64
}

func scanTransferMetadata(scan func(...any) error) (*Transfer, error) {
	t := &Transfer{}
	var manifestSize, size sql.NullInt64
	var etag sql.NullString
	if err := scan(&t.ID, &t.CompressionMode, &t.Count, &t.ExpiryDays,
		&t.CreatedAt, &t.UpdatedAt, &t.ExpiresAt, &t.Status,
		&manifestSize, &size, &etag, &t.DownloadCount, &t.DownloadLimit); err != nil {
		return nil, err
	}
	if manifestSize.Valid {
		t.ManifestSize = manifestSize.Int64
	}
	if size.Valid {
		t.Size = size.Int64
	}
	if etag.Valid {
		t.ETag = etag.String
	}
	return t, nil
}

// ListTransfers returns metadata-only transfer rows (Manifest and TokenHash are
// intentionally zero). Callers needing the manifest must use GetTransfer.
func (s *Store) ListTransfers() ([]Transfer, error) {
	rows, err := s.db.Query(`SELECT ` + transferMetaColumns + ` FROM transfers ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transfer
	for rows.Next() {
		t, err := scanTransferMetadata(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// ListTransferSummaries returns a metadata-only window ordered newest first.
// limit defaults to DefaultTransferListLimit and is capped at
// MaxTransferListLimit; negative offsets are treated as zero.
func (s *Store) ListTransferSummaries(limit, offset int) ([]TransferSummary, error) {
	if limit <= 0 {
		limit = DefaultTransferListLimit
	}
	if limit > MaxTransferListLimit {
		limit = MaxTransferListLimit
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.Query(`SELECT `+transferMetaColumns+` FROM transfers
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TransferSummary
	for rows.Next() {
		var t TransferSummary
		var manifestSize, size sql.NullInt64
		var etag sql.NullString
		if err := rows.Scan(&t.ID, &t.CompressionMode, &t.Count, &t.ExpiryDays,
			&t.CreatedAt, &t.UpdatedAt, &t.ExpiresAt, &t.Status,
			&manifestSize, &size, &etag, &t.DownloadCount, &t.DownloadLimit); err != nil {
			return nil, err
		}
		if manifestSize.Valid {
			t.ManifestSize = manifestSize.Int64
		}
		if size.Valid {
			t.Size = size.Int64
		}
		if etag.Valid {
			t.ETag = etag.String
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PartPath returns the canonical immutable blob path for a part.
func (s *Store) PartPath(transferID string, partNo int) string {
	return filepath.Join(s.BlobDir(transferID), partFileName(partNo))
}
