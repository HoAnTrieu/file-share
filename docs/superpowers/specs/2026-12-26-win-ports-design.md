# Windows rc.5.3: COPY và cổng kết nối

## Mục tiêu
Giữ cửa sổ phản hồi khi clipboard bận. Cho phép sửa HTTP và HTTPS bằng một lần APPLY, không tự bật chia sẻ LAN. Giữ CA, dữ liệu và quy tắc ưu tiên LAN_HTTPS_URL.

## Phương án
Hai nút APPLY cho phép thay đổi riêng từng cổng nhưng dễ gây nhầm. Người dùng chọn một nút chung. Đề xuất giữ một hàng:

    HTTP [ 9999 ]   HTTPS [ 18443 ]   [ APPLY ]

Enter ở cả hai ô và APPLY đều kiểm tra hai số khác nhau trong 1024–65535. Khi HTTPS tắt, lưu số cho lần bật tới. Khi bật, đổi địa chỉ COPY sau khi mở cổng mới thành công. Từ chối đổi khi đang truyền. Nếu cổng bận, giữ cả hai địa chỉ cũ. Không mở rộng phạm vi lắng nghe HTTP.

COPY hiện chờ clip.exe ngay trong vòng lặp giao diện. Đề xuất ghi Unicode bằng Windows clipboard trên luồng riêng, giới hạn thử lại và bỏ qua bấm lặp khi đang xử lý. Chỉ báo thành công sau khi ghi. Chưa xác định nguyên nhân treo toàn máy.
