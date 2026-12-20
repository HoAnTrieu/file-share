# rc.5 — kiểm thử cục bộ

## Backend

Windows amd64, `go test -count=1 -cover ./internal/httpx ./internal/storage ./internal/queue`. Mỗi cột đo tỷ lệ câu lệnh Go đã chạy trong gói tương ứng.

| Mốc | HTTP | Storage | Queue |
|---|---:|---:|---:|
| `35442e8` | 73,3% | 74,3% | 77,1% |
| `d13a686` | 71,2% | 75,1% | 77,1% |
| `34fc43c` | 74,5% | 78,0% | 77,1% |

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
