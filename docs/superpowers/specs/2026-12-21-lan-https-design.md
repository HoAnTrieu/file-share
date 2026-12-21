# HTTPS nội bộ cho Docker/CasaOS

Theo lựa chọn của người dùng, `LAN_HTTPS_URL=https://192.168.1.61:18443` bật một listener TLS phụ khi cần. Mặc định trống. HTTP qua IP không cung cấp Web Crypto; tên miền riêng cần DNS. Dùng IP riêng và CA riêng để giữ E2EE với trình duyệt thông thường. Không tự cài CA hoặc thay đổi Tunnel.

Listener nhận IP IPv4 riêng, kiểm tra Host, Origin và địa chỉ kết nối trực tiếp, bỏ qua thông tin proxy. Bind cổng Docker vào IP LAN trên host; cần firewall vì NAT có thể thay IP nguồn. Dùng chung storage, queue, API với HTTP hiện tại. Link/QR giữ origin trình duyệt. Người dùng ngoài LAN vẫn dùng đường HTTPS công khai cho phiên tạo ở origin công khai.

Sau kiểm tra schema, tạo CA riêng dưới `/data/lan-tls`, giữ khóa ở quyền 0600, thư mục 0700, không có route HTTP phân phối khóa. Chứng chỉ server chỉ cho IP cấu hình. Không âm thầm thay CA hỏng. Hướng dẫn đối chiếu vân tay qua kênh tin cậy, gỡ trust và xoay CA nếu cần. Không thay giao thức, dữ liệu cũ hoặc thiết lập production.
