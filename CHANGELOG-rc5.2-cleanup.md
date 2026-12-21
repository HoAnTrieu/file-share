# rc.5.2 Code Cleanup — 2026-12-22

8 mục cleanup nâng chất lượng code, không thay đổi logic hay tính năng.

Build: `TRANSFER.EXE` 23 MB — SHA-256 `B5BB7DBF555C92AF4EA177118D7F8A2295CF02F7DE5EB7C5B78C1016722B845B`

## Thay đổi

### 1. Xóa vestigial metrics

**Files:** `internal/status/status.go`, `internal/status/status_test.go`, `internal/dashboard/dashboard_test.go`, `internal/httpx/e2ee.go`, `internal/httpx/compression_policy_test.go`

- Xóa `UploadOriginal`, `DownloadOriginal` khỏi struct `Metrics` — luôn bằng 0 trong e2ee-v1, server chỉ thấy ciphertext
- Xóa struct `CompressionStats` và method `RecordStored()` — không có caller nào trong production
- Xóa field `Stored` khỏi `Snapshot` và `stored` khỏi `Tracker`
- Xóa `TestStoredStats` test và các assertion liên quan

### 2. Xóa dead method `ListenAddr()`

**File:** `internal/control/control.go`

- Xóa `Controller.ListenAddr()` — zero callers, `Addr()` và `Port()` đã đủ dùng

### 3. Unexport `BlobDir()` → `blobDir()`

**Files:** `internal/storage/storage.go`, `internal/storage/e2ee.go`, 4 storage test files, 2 httpx test files

- `BlobDir()` chỉ cần dùng nội bộ package `storage` — unexport thành `blobDir()`
- Cross-package tests trong `httpx` chuyển sang `filepath.Dir(srv.st.PartPath(id, 1))`
- Doc comment giữ nguyên: "builds a path string only… provides no confinement"

### 4. Thay `max64`/`min64` bằng built-in `max`/`min`

**Files:** `internal/httpx/server.go`, `internal/httpx/download_stream.go`

- Go 1.25 có built-in `min`/`max` cho mọi ordered type — không cần helper nữa
- Xóa 2 hàm `max64()` và `min64()`, thay 2 call site bằng `max()` và `min()`

### 5. Inline `normalizeCompressionMode()`

**File:** `internal/storage/e2ee.go`

- Hàm chỉ có 1 caller (`CreateTransferWithID`) — inline trực tiếp bằng `switch`
- Xóa function definition, giảm indirection

### 6. Đổi tên parameter `set` → `wasSet`

**File:** `internal/config/config.go`

- `CompressionMode(value string, set bool)` → `CompressionMode(value string, wasSet bool)`
- Tên `wasSet` rõ nghĩa hơn: cho biết biến môi trường `COMPRESS` có được set hay không

### 7. Gộp duplicate `if spec.ranged` check

**File:** `internal/httpx/download_stream.go`

- Hai `if spec.ranged` liên tiếp (set status 206 + set Content-Range) gộp thành 1 block

### 8. Unexport `SocketName` → `socketName`

**File:** `internal/dashboard/dashboard.go`

- Constant chỉ dùng nội bộ trong `SocketPath()` — unexport thành `socketName`

## Xác nhận

| Kiểm tra | Kết quả |
|----------|---------|
| `go vet ./...` | OK |
| `go test -count=1 ./...` | 10/10 pass |
| Build Windows (`GOOS=windows`) | OK |
| Build Linux/Docker (`GOOS=linux`) | OK |
| Build native | OK |
| Dead code scan sau cleanup | Sạch — không còn rác |
