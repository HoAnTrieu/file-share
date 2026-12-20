# rc.5 — kiểm thử cục bộ

## Backend

Windows amd64, `go test -count=1 -cover ./internal/httpx ./internal/storage ./internal/queue`. Mỗi cột đo tỷ lệ câu lệnh Go đã chạy trong gói tương ứng.

| Mốc | HTTP | Storage | Queue |
|---|---:|---:|---:|
| `35442e8` | 73,3% | 74,3% | 77,1% |
| `d13a686` | 71,2% | 75,1% | 77,1% |
| `34fc43c` | 74,5% | 78,0% | 77,1% |
| `344bff4` (Go 1.25, thêm kiểm tra dọn kho) | 74,8% | 75,1% | 77,1% |

Các ca lỗi gồm ghi thiếu byte, hủy request, lỗi SQLite, giải phóng vé, từ chối liệt kê khi thiếu quyền và symlink ở thư mục hoặc tệp. Các ca symlink bị bỏ qua trên Windows do thiếu quyền đã chạy đạt trong `golang:1.24-alpine` trên Linux amd64.

Đo riêng `ListTransfers` với 128 hàng SQLite, mỗi hàng chứa manifest giả 256 KiB. Sau khi tạo dữ liệu và gọi `runtime.GC()`, lấy chênh lệch `runtime.MemStats.TotalAlloc` qua một lần gọi. `d13a686` cấp phát 100.866.992 byte, trả 33.554.432 byte manifest; `feb7003` cấp phát 145.264 byte, trả 0 byte manifest. Đây là tổng cấp phát Go cho truy vấn; số liệu này không đo RAM đỉnh hay tốc độ checkpoint WAL.

## Truyền qua trình duyệt

```sh
docker build --build-arg VERSION=2.0.0-rc.5.0 -t transfer-rc5-soak:local .
python -B tests/rc5_soak.py transfer-rc5-soak:local
python -B tests/rc5_soak.py transfer-rc5-soak:local --interrupt --mib 1
python -B tests/rc5_soak.py transfer-rc5-soak:local --interrupt --mib 9
python -B tests/rc5_soak.py transfer-rc5-soak:local --mib 10240
```

Chạy từ thư mục gốc với Python 3.11+, Playwright và Chromium. Trên Windows script dùng Docker trong WSL Ubuntu-22.04. Cần chỗ trống cho cả nguồn và bản nhận. Mỗi lượt tạo riêng một container, volume tạm, cổng loopback và hồ sơ Chromium. Giới hạn bộ nhớ container và tổng bộ nhớ kèm swap đều là 256 MiB. Đọc `memory.peak` và `memory.events` từ cgroup v2, bao gồm cache tệp của container, không gồm Chromium.

Từng MiB của nguồn lặp lại chỉ số khối 32 bit little-endian; dữ liệu này rất dễ nén với AUTO. Trang gửi đọc tệp thật, trang nhận dùng `FileSystemWritableFileStream` thật qua OPFS thay cho hộp thoại chọn tệp. Python đối chiếu SHA-256 tệp trên đĩa sau khi đóng trình duyệt. Thời gian trước Create gồm thao tác giao diện và đọc băm; phần gửi còn lại gồm đọc lại, nén, mã hóa, PUT và Complete. Không suy ra thông lượng ZIP/RAR, hiệu năng Tunnel hoặc hành vi hộp thoại hệ điều hành từ thử nghiệm này.

`--interrupt` cắt byte cuối của phản hồi đầu tiên sau khi trình duyệt nhận dữ liệu từ Go. Giới hạn fixture này ở 16 MiB. Kiểm tra đúng một lần tải lại HTTP 206 từ API và hash cuối. Với nguồn 1 MiB, Chromium yêu cầu `bytes=0-`; với nguồn 9 MiB, Chromium yêu cầu `bytes=8272-` (hai bản ghi nén đã xác minh). Cả hai lượt đều khớp SHA-256.

### Lượt 10 GiB (21/12/2026)

Ảnh thử cục bộ `transfer-rc5-soak:local`, manifest `sha256:852610c21ba8facb6b086f72fbd27f13a092063c467a62ab7abac72862bd11ff`, xây bằng Go 1.24 từ workspace trong lúc tích hợp trang gửi, trước khi nâng Go và chỉnh xử lý JSON qua proxy. Docker Linux amd64 trong WSL, Chromium trên Windows, một lượt loopback.

| Phép đo | Kết quả |
|---|---:|
| Nguồn và tệp nhận | 10.737.418.240 byte |
| Trước Create | 300,76 s |
| Từ Create đến hiện link | 318,05 s |
| Mở trang nhận đến ghi xong | 397,10 s |
| Đỉnh bộ nhớ cgroup | 52.957.184 byte |
| `oom` / `oom_kill` | 0 / 0 |

SHA-256 Python của nguồn và tệp nhận: `613ac6b632f4ceae9046d8795e33a461a17b8d520031a6be577572d9d4ebe236`.

### Dữ liệu khó nén

`python -B tests/rc5_soak.py transfer-rc5-soak:local --mib 512 --noise` tạo 512 MiB bằng `random.Random(5).randbytes`, cùng ảnh thử ở trên. Cả hai lượt đều lưu 524.808 KiB dưới `/data/blobs` theo `du -sk` và khớp SHA-256 `10d823fc4d0cef993458e1812a2727058aa215e8011bd8576ee190b807442254`.

| Lượt | Trước Create | Gửi còn lại | Nhận | `memory.peak` (byte) | `memory.events max` |
|---|---:|---:|---:|---:|---:|
| 1 | 18,60 s | 70,27 s | 18,25 s | 272.691.200 | 8.479 |
| 2 | 22,21 s | 58,43 s | 21,47 s | 269.131.776 | 5.681 |

Không có OOM hoặc OOM kill. Cgroup báo đỉnh cao hơn mức đặt 268.435.456 byte. Lượt 2 xác nhận `memory.max` đúng 256 MiB; **cuối lượt**, `memory.stat` ghi 253.296.640 byte `file`, 8.249.344 byte `anon`, 2.453.504 byte `kernel`. Không có phân rã tại thời điểm đỉnh. Các phép đo xác nhận hoạt động dưới cấu hình Docker này, chưa chứng minh mức sử dụng tức thời luôn dưới 256 MiB.

## Kiểm tra lại bằng Go 1.25

Từ `fa946ff`, script truyền thử và Compose đều giới hạn 256 PID, bỏ toàn bộ Linux capabilities, bật `no-new-privileges`, đặt trần RAM và tổng RAM + swap bằng nhau (256 MiB). `tests/rc5_release.py --docker` kiểm tra cấu hình Compose và `docker inspect`, phiên bản, API quản trị, restart và từ chối kho cũ.

Lượt 10 GiB đầu tiên trên Go 1.25 (trước thay đổi khôi phục `a9f7671`), SHA-256 `/transfer` là `e41c01a1e09e79e371c46609efa5da586d522831800c222571087699de8ad040`: 283,15 s trước Create, 248,88 s gửi còn lại và 346,36 s nhận. Hash tệp khớp mốc Go 1.24, `du -sk` cho `blobs` là 20.560 KiB; `memory.peak=51699712` byte, `max=0`, `oom=0`, `oom_kill=0`.

Ảnh từ `a9f7671`, SHA-256 `/transfer` là `f089731166d75cdbaae95e6fb30a6f796ce30d6c72a75bfe7f6374db84ef2205`:

- `--mib 10240`: SHA-256 tệp nhận khớp nguồn `613ac6b632f4ceae9046d8795e33a461a17b8d520031a6be577572d9d4ebe236`. Trước Create 247,82 s, gửi còn lại 248,71 s, nhận 340,74 s (tổng 837,27 s). Kho `blobs` chiếm 20.560 KiB trên đĩa. Đỉnh cgroup 50.987.008 byte (48,63 MiB), `memory.max=268435456`, `max=0`, `oom=0`, `oom_kill=0`.
- `--interrupt --mib 9`: tiếp tục tại `bytes=8272-`, HTTP 206, SHA-256 đúng.
- `--noise --mib 512`: cùng SHA-256 với hai lượt trước, 16,86 s trước Create, 69,19 s gửi còn lại, 21,76 s nhận. Đỉnh 269.139.968 byte, cao hơn trần cấu hình 704.512 byte. `memory.events`: `max=6009`, `oom=0`, `oom_kill=0`. Cuối lượt: `file=253280256`, `anon=8273920`, `kernel=2453504` byte.
- Kiểm tra bổ sung trên Chromium: QR cho URL loopback 94 ký tự được OpenCV giải mã đúng sau khi bỏ ép ảnh xuống 120 px và thêm khoảng trắng. Script soak kiểm tra kích thước phần ảnh hiển thị trên desktop.
