# Đo nén chọn lọc trên trình duyệt — giai đoạn 1

Mục tiêu: xác định khi nào AUTO có thể giảm thời gian chờ trước PUT mà vẫn giữ lợi ích nén log. Tách phép đo này khỏi thay đổi mã hóa để có mốc so sánh khi thêm E2EE. Cơ sở: [nghiên cứu rc.4.0](../../research/2026-12-20-transfer-compression-e2ee.md).

## Phương án

Hướng đã chọn là đánh giá từng part trước khi nén toàn bộ. So sánh với RAW (chi phí truyền gốc) và AUTO rc.4.0 (nén toàn bộ, giữ nếu nhỏ hơn). Mẫu đầu tệp duy nhất rẻ nhưng dễ bỏ sót tệp hỗn hợp. Đề xuất dùng GZIP có sẵn trước khi cân nhắc LZ4/WASM để tránh thêm phụ thuộc.

## Phạm vi đề xuất

- Dùng Playwright với máy chủ rc.4.0 trên loopback và kho tạm riêng. Chỉ thay cách chọn nén trong trang thử. Giữ luồng upload thật, part 4 MiB, tối đa 3 PUT đồng thời, retry cùng body, Complete và GET. Không đổi mặc định sản phẩm, Cloudflared, CasaOS, volume, image hay phiên bản.
- Với part lớn hơn 64 KiB, nối 16 KiB đầu, 32 KiB giữa và 16 KiB cuối. Thử ba mức tiết kiệm tối thiểu 1%, 5%, 10% trên mẫu. Nếu đạt, nén toàn part và chỉ giữ khi nhỏ hơn RAW. Part nhỏ hơn hoặc bằng 64 KiB dùng AUTO hiện tại một lần. Ghi nhận cả trường hợp mẫu dự đoán sai.
- Dùng dữ liệu tái tạo được: ZIP chứa dữ liệu khó nén, ngẫu nhiên, log, hỗn hợp theo part và trong part, đuôi ngắn. Thêm ZIP/RAR thực khi có tệp được phép dùng. Không tải tệp cá nhân ra ngoài. Thử mẫu dễ nén bao quanh dữ liệu khó nén và trường hợp ngược lại.
- Chạy ít nhất 5 lượt mỗi tổ hợp, luân phiên thứ tự, cùng SHA-256 đầu vào và phiên bản trình duyệt. Ghi riêng thời gian lấy mẫu, nén toàn phần, PUT, Complete, từ bấm gửi đến có link, số lần nén toàn phần, byte PUT kể cả retry, lỗi, CPU và RAM nếu đo được. Không cộng thời gian các tác vụ song song thành thời gian thực. Kiểm tra SHA-256 sau tải từng lượt.

## Tiêu chí quyết định

Loại phương án sai dữ liệu; báo riêng lỗi và lượt dừng. So trung vị và khoảng dao động. Ưu tiên phương án giảm số lần nén toàn phần và thời gian chuẩn bị ZIP, giữ mức tiết kiệm byte của log và tệp hỗn hợp gần AUTO. Nếu chênh lệch thời gian hoàn tất nằm trong dao động, hoặc bỏ sót nhiều dữ liệu dễ nén, giữ AUTO hiện tại và công bố giới hạn. Xuất CSV và báo cáo theo loại tệp. Chưa chọn ngưỡng phát hành.

Kết quả cục bộ chỉ kiểm tra chi phí trình duyệt và tính đúng của đường truyền thử. Cần đối chứng riêng cùng máy 50 km, cùng hostname và cùng tệp trước khi quy nguyên nhân cho CPU hay mạng. Web Worker, tích hợp vào sản phẩm và E2EE thuộc các bước sau. Giai đoạn này chưa bảo vệ nội dung bằng E2EE.
