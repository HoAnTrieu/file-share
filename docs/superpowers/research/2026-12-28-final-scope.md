# TRANSFER.EXE 2.0.0 — phạm vi rút gọn và ý tưởng để sau

Mục tiêu: phát hành sớm cho cá nhân/Homelab, Windows EXE và Docker/CasaOS. Nền `release/2.0.0-rc.5.3` tại `405b5a3`, không nhập toàn nhánh AWS. Giữ một file/một link, không tài khoản, E2EE, SHA-256, resume, queue, xóa fragment sau khi đọc khóa. Không thêm chức năng người gửi.

## Một tính năng đề xuất cho Final (chờ chốt)

**Ngân sách lưu trữ toàn máy chủ do chủ máy đặt.** Giữ nguyên hành vi khi chưa đặt trần. Khi bật, kiểm tra đồng thời ngân sách và dung lượng đĩa thực, tính cả phần còn phải ghi của phiên đã nhận. Dành chỗ nguyên tử, không đếm trùng retry/resume, phục hồi sau restart, thu hồi khi hủy/hết hạn. Khi hoàn tất, chuyển từ dự trù sang số byte thực lưu. Tính dự phòng cho metadata và overhead E2EE, không trông chờ biết chính xác kích thước plaintext. Trả 507 với thông báo rõ; không xóa link còn hạn. Đây không phải giải pháp bảo đảm công bằng giữa người dùng.

Kiểm tra tối thiểu: hai yêu cầu cùng tranh phần trống cuối, gần đầy ổ, retry, restart, hủy, cleanup, giữ được link rc.5.3 cũ. Cập nhật chính sách VI/EN đúng hành vi thực tế, không hứa chống bot.

## Để sau Final — chưa phải mặc định

- Giới hạn phiên chưa hoàn tất theo IP và toàn server (gợi ý 3/IP, 20 tổng). Resume không tạo phiên mới. Phân biệt với số slot truyền và số lượt chờ.
- Quota IP: A lượng truyền cửa sổ trượt (ví dụ 20 GiB/24h); B lượng đang chiếm, trả quota khi xóa/hết hạn; C kết hợp. Chưa chọn. Xét NAT, IP sau proxy, retry, thời gian lưu nhận dạng, miễn trừ mạng tin cậy nhưng không vượt ngân sách toàn cục.
- Cảnh báo sớm, giới hạn tốc độ tạo phiên, phát hiện tạo rồi bỏ dở, giới hạn tạm thời. Không tự mở rộng ổ. Xem [nghiên cứu](2026-12-27-upload-abuse-and-storage-exhaustion.md).
- Tùy chỉnh giới hạn file, mốc hạn và thời điểm tính hạn, queue, thời gian dọn, nén, nhận diện; đồng bộ web với cấu hình EXE/Docker. UX VI/EN, âm thanh mặc định tắt, thiết bị thật, giới hạn tải Blob 64 MiB. Không tự thay đổi hạn link cũ.
- Chính sách: lưu trữ, sử dụng hợp lý, quyền từ chối, dữ liệu IP nếu có, giới hạn E2EE, đồng ý lại khi thay đổi lớn. Kiểm thử 10 GiB thật, chạy dài ngày, backup/restore; ghi rõ phần chưa chứng minh.

## Phát hành

README trình bày kết quả rc.5.3 tách khỏi Final/AWS, ảnh thật, cách chạy, giới hạn và WSL đang phát triển. Chưa có nhánh WSL trên origin lúc kiểm tra. Giữ `short-time` nguyên trạng trong lúc benchmark. Đề xuất lưu từng nhánh cũ bằng tag `archive/<tên nhánh gốc>` và bảng tra commit; xác minh tag trên remote trước khi cân nhắc xóa nhánh theo phê duyệt. Không di chuyển tag/image cũ.
