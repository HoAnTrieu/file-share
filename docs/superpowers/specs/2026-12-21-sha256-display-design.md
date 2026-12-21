# Hiển thị SHA-256 khi gửi và nhận

Người gửi cần biết vì sao tiến độ chạy hai lượt. Hai bên có thể sao chép mã SHA-256 của file gốc mà không cần chạy công cụ riêng.

## Cách thực hiện

Giữ hai lượt theo lựa chọn của người dùng. Băm trong lúc gửi để bỏ lượt đầu sẽ cần thay đổi cách nhận diện file khi khôi phục và kiểm tra nguồn thay đổi, ngoài phạm vi này.

- Khi đọc file lần đầu, ghi rõ `1/2 · HASHING FILE (SHA-256)` cạnh phần trăm. Khi gửi, hiển thị `2/2 · UPLOADING` và giữ thông tin part, hàng đợi, xác minh, lỗi như hiện tại.
- Khi băm xong, hiện đủ 64 ký tự và nút `COPY SHA-256`. Giữ mã bên cạnh kết quả chia sẻ. Xóa mã cũ khi đổi file hoặc đặt lại giao diện.
- Trang nhận hiện SHA-256 dự kiến sau khi giải mã manifest, kèm nút sao chép. Chỉ báo `SHA-256 MATCHED` sau khi kiểm tra và lưu thành công. Không giữ thông báo thành công khi thử lại hoặc lỗi.
- Dùng dữ liệu đã có trên trình duyệt. Không thêm lượt đọc file, không đưa mã băm gốc vào URL, log hoặc API dạng rõ. Giữ E2EE, resume và giao thức hiện tại.
- Kiểm thử hai giai đoạn, sao chép đúng mã trên hai trang, đổi file, tải thành công và lỗi xác minh.
