# HTTPS nội bộ tự tạo cho TRANSFER.EXE Windows

## Mục đích

Bản EXE Windows có thể phục vụ giao diện E2EE qua HTTPS trực tiếp trên địa chỉ
IPv4 riêng của máy Windows. Người dùng trong LAN có thể mở link và QR bằng
`https://<IP-LAN>:<cổng>` mà không cần Cloudflare Tunnel hoặc reverse proxy.

HTTP hiện tại vẫn giữ nguyên cho loopback và các cấu hình cũ. HTTPS LAN là
tùy chọn, mặc định tắt. Không có đường hạ cấp sang bản rõ.

## Phạm vi

- Tích hợp `internal/lanhttps` vào `main_windows.go`.
- Đọc `LAN_HTTPS_URL`, ví dụ:
  `https://192.168.1.43:18443`.
- Tạo và lưu CA riêng trong `<data-dir>\lan-tls\`.
- Tạo chứng chỉ máy chủ có đúng một IP SAN, giữ khóa CA trên máy Windows.
- Chạy listener HTTPS song song với listener HTTP hiện do `control.Controller`
  quản lý.
- Dùng chung `httpx.Server`, storage, queue, cleanup và trạng thái dashboard.
- Dashboard hiển thị cả URL HTTP và HTTPS.
- Thêm hướng dẫn mở firewall Private network, xuất `ca.crt`, kiểm tra SHA-256
  và cài CA trên từng thiết bị.

## Không làm

- Không tự cài CA vào Windows Certificate Store.
- Không tự mở Windows Firewall hoặc thay đổi network profile.
- Không thay đổi Cloudflare Tunnel, `PUBLIC_URL`, giao thức E2EE hoặc format
  database.
- Không dùng chứng chỉ công khai hay tự động tải CA từ server.
- Không cho phép cấu hình IP công khai, hostname, URL có path/query/fragment,
  hoặc cổng đặc quyền.

## Các phương án

### 1. Listener TLS trực tiếp trong EXE — chọn

`main_windows.go` tạo HTTP handler một lần, khởi động `control.Controller` cho
HTTP như hiện tại, rồi tạo listener TCP riêng từ `LAN_HTTPS_URL`, bọc bằng
`lanhttps.Wrap` và `tls.Config`. Shutdown của GUI đóng cả hai listener. Cách này
giữ hành vi và bảo mật giống bản Docker, không thêm tiến trình phụ.

### 2. Reverse proxy Windows

IIS, Caddy hoặc nginx xử lý TLS bên ngoài. Cách này tránh mã mới trong EXE
nhưng không đáp ứng yêu cầu tự tạo CA và làm người dùng phải cài thêm phần mềm.

### 3. Chứng chỉ thủ công bằng PowerShell

Người dùng tự tạo CA/chứng chỉ trước khi chạy EXE. Cách này đẩy phần khó sang
người dùng, không nhất quán với Docker và không đáp ứng “tự tạo”.

## Thiết kế kỹ thuật

### Cấu hình

`LAN_HTTPS_URL` trống thì EXE không đọc hoặc tạo thư mục `lan-tls`, không bind
cổng HTTPS và không thay đổi URL dashboard.

Khi có giá trị, `lanhttps.Parse` chỉ chấp nhận:

- scheme `https`;
- IPv4 private;
- cổng 1024–65535;
- không userinfo, path, query hoặc fragment;
- dạng canonical đúng bằng `https://<IPv4>:<port>`.

Nếu cấu hình sai, CA hỏng hoặc cổng không bind được, EXE báo lỗi trong
dashboard và không khởi động listener HTTPS. HTTP listener có thể tiếp tục
chạy nếu đã khởi động trước đó; lỗi cấu hình LAN phải hiển thị rõ để người
dùng sửa được.

### CA và chứng chỉ

CA được lưu ở `<data-dir>\lan-tls\ca.crt` và `ca.key`. `TLSConfig` dùng cùng
logic với Linux:

- CA ECDSA P-256, thời hạn 10 năm;
- khóa CA không được gửi qua HTTP/HTTPS;
- chứng chỉ máy chủ ECDSA P-256, thời hạn 90 ngày;
- chỉ có IP SAN tương ứng với địa chỉ trong `LAN_HTTPS_URL`;
- tự cấp chứng chỉ mới trong vòng 7 ngày trước khi hết hạn;
- CA, khóa sai, thiếu, symlink hoặc thư mục không an toàn làm listener fail
  closed, không tự thay CA đã có.

Trên Windows không dựa vào bit permission POSIX. Bản EXE phải dùng file thường,
không chấp nhận reparse point/symlink cho thư mục hoặc hai file CA; khóa nằm
trong thư mục dữ liệu của người dùng hoặc ProgramData theo cấu hình hiện có.
Tài liệu yêu cầu bảo vệ ACL của thư mục dữ liệu và không sao chép `ca.key`.

### Listener và origin

Listener HTTPS bind theo port trong URL. Với Docker, host IP được dùng ở
port mapping; với EXE Windows, listener bind `0.0.0.0:<port>` để nhận kết nối
từ card LAN. `lanhttps.Wrap` kiểm tra:

- TLS đang hoạt động;
- peer là IPv4 private;
- `Host` chính xác bằng `<IP>:<port>`;
- Origin rỗng cho client CLI hoặc đúng `https://<IP>:<port>` cho browser;
- xóa `X-Forwarded-For` và `X-Real-IP` trước shared handler.

Firewall Windows vẫn là trách nhiệm người dùng. Hướng dẫn chỉ cho phép rule
TCP trên profile Private và subnet tin cậy.

### Vòng đời GUI

- HTTP `control.Controller` tiếp tục phụ trách đổi cổng/restart từ GUI.
- Cổng HTTPS lấy từ `LAN_HTTPS_URL` cố định lúc khởi động; đổi HTTP port không
  đổi HTTPS port.
- Nút Restart dừng và khởi động lại cả HTTP và HTTPS, giữ CA và storage.
- Thoát GUI gọi shutdown cho cả hai listener trước khi đóng storage.
- Dashboard URLs có HTTPS LAN trước hoặc cùng với các URL HTTP hiện có.
- Nếu HTTP đổi port, URL HTTPS vẫn được giữ nguyên.

## Kiểm thử

1. Unit Go trên Windows:
   - cấu hình tắt và URL sai;
   - CA tạo lần đầu, giữ qua restart, lỗi khóa/cert, reparse point;
   - IP SAN, renewal và TLS tối thiểu;
   - Host, Origin, peer private và proxy-header filtering.
2. Integration local:
   - build EXE rc.5.2;
   - khởi động với data directory tạm và LAN HTTPS;
   - `curl --cacert` tới health endpoint;
   - Chromium với CA được tin cậy hoặc pin SPKI upload/download, link và QR;
   - HTTP loopback vẫn hoạt động;
   - restart giữ CA và đọc được transfer cũ.
3. Regression:
   - `go test -count=1 ./...`;
   - `go test -race ./...`;
   - `go vet ./...`;
   - các suite upload/download/crypto hiện có.

## Kết quả mong đợi

Một EXE Windows duy nhất có thể chạy HTTP loopback như hiện tại và HTTPS LAN
với CA tự tạo khi người dùng bật rõ ràng. Browser dùng HTTPS LAN có Web Crypto,
link/QR giữ đúng origin LAN, dữ liệu vẫn E2EE và không có bí mật CA trong
request, log hoặc database.
