# TRANSFER.EXE 2.0.0-rc.3.1 — benchmark CasaOS, 20/12/2026

**02:36:23–02:40:05 (UTC+7)** · Chromium 156.0.8078.4 qua Playwright trên Windows. Mục tiêu: so sánh đường truyền và số PUT song song, kiểm tra phục hồi. Không phải thử nghiệm chạy liên tục nhiều ngày.

## Thiết lập

- Cùng máy khách, lần lượt qua HTTP LAN cổng 18080 và HTTPS Cloudflare Tunnel. Cùng phiên bản theo `/api/healthz`, một vị trí mỗi chiều. Hàng đợi trống trước và sau từng lượt; không đo liên tục trong lượt.
- Máy chủ theo thông tin chủ máy: Ubuntu 24.04.3, i5-8250U, 7,6 GiB RAM, Docker linux/amd64; SQLite và blobs trên HDD ext4 qua mergerfs. Không đo CPU, I/O, uptime hoặc lưu lượng vật lý đồng thời. Không thay đổi cấu hình server.
- Một mẫu nhị phân ngẫu nhiên 100 MiB, mẫu 50 MiB là nửa đầu. 1 MiB = 1.048.576 byte. Mỗi lượt tạo một phiên riêng, chọn hạn 1 ngày. Server đề nghị gzip; tổng kích thước PUT thành công bằng kích thước gốc. Không dùng làm benchmark nén. Tổng dữ liệu hữu ích 600 MiB mỗi chiều, không tính phần truyền lại và overhead.
- Lượt 1–2 dùng giao diện mặc định. Lượt 3–5 dùng Playwright thay riêng hằng `concurrency` trong bản JS trả về cho trình duyệt, lần lượt 1/2/3; số PUT đồng thời tối đa quan sát đúng 1/2/3. Lượt 6–7 dùng 3 luồng, chủ động tạo lỗi phía trình duyệt. Mỗi lượt dùng context mới, cùng tiến trình Chromium.
- Upload: từ trước thao tác click đến khi thẻ chia sẻ hiện ra, gồm tạo phiên và hoàn tất. Mỗi phần 4 MiB, phần cuối mẫu 50 MiB là 2 MiB. Download: GET không cache của chính phiên vừa upload đến khi đọc hết vào RAM, trừ lượt 7 dùng giao diện lưu vào OPFS và tính cả thời gian nối lại. Đối chiếu SHA-256 toàn tệp ngoài khoảng đo. Tốc độ hữu ích = MiB gốc × 1000 / thời gian ms.

## Kết quả theo thứ tự chạy

| # | Đường / tình huống | MiB | Luồng UP | UP s | UP MiB/s | DOWN s | DOWN MiB/s | PUT trung vị ms | Complete ms |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | LAN mặc định | 100 | 3 | 8,546 | 11,701 | 1,496 | 66,845 | 570 | 743 |
| 2 | Tunnel mặc định | 100 | 3 | 25,386 | 3,939 | 6,672 | 14,988 | 2511 | 854 |
| 3 | Tunnel | 100 | 1 | 43,604 | 2,293 | 5,014 | 19,944 | 1534 | 864 |
| 4 | Tunnel | 100 | 2 | 39,009 | 2,564 | 5,854 | 17,082 | 2545 | 856 |
| 5 | Tunnel | 100 | 3 | 28,167 | 3,550 | 4,865 | 20,555 | 2953 | 850 |
| 6 | Tunnel ngắt PUT | 50 | 3 | 17,089 | 2,926 | 2,437 | 20,517 | 2870 | 512 |
| 7 | Tunnel ngắt GET | 50 | 3 | 8,120 | 6,158 | 3,675 | 13,605 | 1564 | 518 |

**7/7 SHA-256 khớp.** Lượt 6 đặt hẹn hủy PUT số 7 sau 150 ms, ghi nhận AbortError sau 282 ms; gửi lại phần 7 nhận 204. Tổng 14 PUT cho 13 phần. Lượt 7 hủy đọc sau 12 MiB, yêu cầu `bytes=12582912-`, nhận 206 với `Content-Range: bytes 12582912-52428799/52428800`. Không ngắt mạng máy chủ và không mô phỏng kết nối treo vô thời hạn.

## Diễn giải và cách dùng lại

Trong cặp 1–2, LAN nhanh hơn khoảng 2,97 lần khi gửi và 4,46 lần khi nhận. Lượt 5 gửi nhanh hơn lượt 3 khoảng 55%. Không suy ra 3 luồng luôn tối ưu: mỗi cấu hình thử nghiệm chỉ đo một lần, thứ tự cố định, không kiểm soát cache/ISP. Download chỉ dùng một luồng; khác biệt DOWN không phải tác động đã được chứng minh của số luồng UP. Không gộp số đo 16 MiB trước đây vào trung bình này.

- [runs.csv](runs.csv): mở bằng Excel, phân cách dấu phẩy, số thập phân dùng dấu chấm. `end` sau xác minh; không lấy `end-start` để tính tốc độ. Trung vị PUT chỉ gồm lần thành công.
- [events.jsonl](events.jsonl): dòng đầu ghi trình duyệt và hash nguồn. Mỗi lượt gồm cấu hình, health/hàng đợi trước, các request upload, GET/hàng đợi sau và hash đích. `start` của request là Unix ms; `ms` đo từ fetch đến header hoặc lỗi, không phải thời gian đọc hết GET. `bytes` là kích thước body yêu cầu dạng buffer, không phải số byte thực sự đã qua mạng. Không lưu URL chia sẻ hoặc vé.
- Đối chứng lần sau: lặp theo mốc uptime 24/48/72/120 giờ, đảo thứ tự đường truyền và số luồng, tối thiểu ba mẫu mỗi cấu hình, lấy dashboard và chỉ số đĩa trước/sau. Không xóa volume để tạo mốc so sánh.
