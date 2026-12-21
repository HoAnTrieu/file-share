# rc.5.1: phục hồi upload và nâng cấp

Kiểm thử cục bộ trên Windows, Chromium và Docker Linux/amd64 qua WSL. Các số liệu ở đây không đo đường truyền công khai hoặc tài nguyên máy CasaOS.

## Mất kết nối

- Mã cũ dừng sau ba PUT khi trình duyệt gặp lần lượt reset kết nối, 502 và 429. Sau sửa, thử nghiệm tiếp tục qua vé hết hạn, một GET trạng thái trả 502 và ba lần Complete trả 503. Các lần thử lại giữ nguyên nội dung bản mã. Tệp nhận khớp nguồn (`test_busy_recovery` trong `tests/rc5_upload.py`).
- Chặn riêng PUT bằng Playwright trong 60 giây tính từ PUT đầu, để server chạy với đồng hồ thực. Với file 65.536 byte, thời điểm PUT tính bằng giây là 0; 1,03; 3,06; 7,08; 15,11; 31,12; 47,14; 63,17 và 63,20. Có hai vé, một bản mã duy nhất. Server cấp vé mới sau khi vé cũ hết hạn. Xác minh nội dung tải về thành công.
- `test_retry_limits` rút ngắn thời gian đợi trong trình duyệt để kiểm tra giới hạn: tối đa 8 lần chờ cho lỗi tạm thời, tổng lịch đợi 79 giây, chưa gồm thời gian xử lý request. HTTP 507 dừng ngay. Cả hai trường hợp giữ phiên để gửi tiếp khi khả dụng. Hủy chủ động xóa trạng thái.

## Image rc.5.1

`hoantrieu/file-transfer-exe:2.0.0-rc.5.1`, SHA-256 của `/transfer`: `d83dd75d3a7a118a52a80a9093cf2dc5cf708e1522d5b08d13ae433e24614bd6`.

- Tạo bản ghi E2EE trên rc.5.0, dừng container, dùng lại volume thử nghiệm trên rc.5.1. Cả hai lần tải đều xác minh được manifest, bản mã và SHA-256 gốc.
- `python -B tests/rc5_soak.py hoantrieu/file-transfer-exe:2.0.0-rc.5.1 --interrupt --mib 9 --noise`: HTTP 206 từ byte 8.388.666, SHA-256 khớp, đỉnh bộ nhớ cgroup 20.156.416 byte, không OOM.
- `tests/casaos_terminal.sh` kiểm tra UID/GID, quyền ghi, dashboard và restart trên container tạm.

## Phân biệt lượt thử 10 GiB

Lượt đầu chạy `transfer-rc5-abc:local` trước khi đổi số phiên bản. Trang gửi hiện link sau 267,858 + 1.332,001 giây. Sau khi script đóng tab gửi, Playwright báo `TargetClosedError` tại `ctx.new_page()` trước khi mở trang nhận. Không có kết quả tải hoặc SHA-256 đích. Đỉnh cgroup 271.560.704 byte, giới hạn 268.435.456 byte, `oom=0`, `oom_kill=0`. Chưa xác định nguyên nhân Chromium đóng.

Script cập nhật chạy hai tiến trình Chromium headless với hồ sơ riêng. Bên nhận chỉ có link chia sẻ; cả hai bên phải hiển thị SHA-256 khớp nguồn. Python đọc lại tệp đã lưu và so SHA-256 độc lập. Đồng hồ nhận bắt đầu ngay trước khi mở link, sau khi đã khởi động trình duyệt nhận. Thử lại 9 MiB có ngắt kết nối với hai hồ sơ thành công (206 từ byte 8.388.666).

## Kết quả 10 GiB trên image rc.5.1

`python -B tests/rc5_soak.py hoantrieu/file-transfer-exe:2.0.0-rc.5.1 --mib 10240 --noise`

| Chỉ số | Kết quả |
|---|---:|
| Trước Create (gồm băm nguồn) | 250,798 s |
| Từ Create đến khi có link và QR | 1.069,004 s |
| Tổng gửi | 1.319,802 s · 7,76 MiB/s |
| Mở link, giải mã, xác minh và lưu qua OPFS | 373,129 s · 27,44 MiB/s |
| Dung lượng thư mục blobs | 10.496.080 KiB |
| Đỉnh cgroup / giới hạn cấu hình | 273.965.056 / 268.435.456 byte |
| `memory.events` max / oom / oom_kill | 187096 / 0 / 0 |

Tệp nhận đủ 10.737.418.240 byte, SHA-256 `62a3e0ad7bd187293568cf33a19b9bd50b6320270e681607d821d70af3417554` khớp nguồn. Đỉnh cgroup vượt mức cấu hình 5,27 MiB. Cuối lượt, `file=240652288`, `anon=12689408`, `kernel=10797056` byte. Các số cuối lượt không cho biết thành phần tại đỉnh.

Đã xác minh pull ẩn danh trên Docker Hub, digest của image index: `sha256:30e00ebedf8a9d3ee9e6e2da21707e285473102b540ee0a6fe8eeed2abe90bd2` (`linux/amd64`). Chưa thử rc.5.1 trên CasaOS hoặc qua Tunnel.
