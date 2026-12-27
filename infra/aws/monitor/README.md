# TRANSFER.EXE – theo dõi AWS trên Windows

Mở `Open.cmd`, chọn **Ghim** để luôn thấy bảng. Đóng cửa sổ để dừng lấy mẫu. Mỗi cửa sổ chạy độc lập; chỉ mở một bản. Không có dịch vụ nền, cổng lắng nghe, lịch sử trên đĩa hay cảnh báo khi đã đóng.

- HTTPS và hàng đợi: 15 giây. EC2: 60 giây qua Systems Manager, một lần chạy lệnh mỗi chu kỳ. Đây là tác vụ có thể xuất hiện trong lịch sử SSM. Số liệu cộng gộp, không lưu IP, URL chia sẻ, khóa hay tên file.
- CPU trừ idle và iowait; RAM dựa trên MemAvailable; ổ đĩa hiển thị dung lượng filesystem. Mạng là Mbps trung bình qua card có tuyến mặc định, gồm cả lưu lượng quản trị. Mẫu đầu đo khoảng một giây, các mẫu sau lấy chênh lệch giữa hai lần đọc. Không lấy các số này thay cho kết quả benchmark.
- Cảnh báo cục bộ: CPU hoặc RAM ≥ 90%, ổ còn dưới 20%, ≥ 100 kết nối TCP web, ≥ 20 kết nối SYN-RECV hoặc ≥ 5 lượt chờ. Đây là ngưỡng gợi ý; tải hợp lệ cũng có thể vượt ngưỡng. Không phát hiện chắc chắn bot, không chặn IP, không tự thay đổi AWS. Có thể bỏ lỡ đột biến ngắn.
- Nếu mất mẫu EC2, kiểm tra kết nối và đăng nhập lại profile `personal` bằng `aws login --profile personal` rồi đợi chu kỳ sau. Bảng dùng quyền gửi lệnh SSM; lệnh cố định chỉ đọc, **quyền của profile có thể rộng hơn**. Chỉ chạy mã đã tin cậy. Không lưu thông tin đăng nhập cùng chương trình.

Thiết lập lại nếu cần, từ thư mục này trong PowerShell:

```powershell
python -m venv "$env:LOCALAPPDATA\TransferMonitor\venv"
& "$env:LOCALAPPDATA\TransferMonitor\venv\Scripts\python.exe" -m pip install "boto3[crt]==1.45.8"
python -B test_monitor.py
.\Open.cmd
```

Bản cài cục bộ ở `%LOCALAPPDATA%\TransferMonitor` độc lập với nhánh Git. Khi cập nhật, đóng cửa sổ rồi sao chép `monitor.py`, `cloud-pulse.ico`, `Open.cmd` và `README.md` vào đó. Lối tắt **TRANSFER AWS** trên Desktop dùng cùng biểu tượng `cloud-pulse.ico`.
