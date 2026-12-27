# Ghi chú nghiên cứu: lạm dụng upload và đầy dung lượng

> Ghi chú nghiên cứu cho bản final. Chưa phải quyết định sản phẩm hay kế hoạch triển khai. Chưa thay đổi code hoặc hạ tầng AWS.

## Bối cảnh TRANSFER.EXE

- AWS hiện là một máy EC2 với ổ dữ liệu EBS mã hóa 38 GiB, truy cập web dự kiến qua DNS-only trực tiếp.
- Bản short-time dự kiến giới hạn 6 GiB/tệp; hạn link 1, 3, 5, 6, 9, 12, 24, 48 giờ, mặc định 5 giờ.
- Server hiện giữ reserve 200 MiB và có kiểm tra dung lượng trống lúc tạo upload; kiểm tra chưa đặt chỗ nguyên tử cho toàn bộ dung lượng các upload chưa hoàn tất.
- Upload mặc định đồng thời 1, API tạo phiên giới hạn 10 lần/phút/IP, phiên upload dở được dọn sau 24 giờ không hoạt động.
- Dữ liệu E2EE hợp lệ chưa hết hạn không được xóa sớm chỉ để giải phóng dung lượng.
- Mục tiêu hướng tới là bản final, ưu tiên chi phí thấp. Các lựa chọn dưới đây cần được hướng dẫn/chốt tiếp trước khi triển khai.

## Cách hệ thống khác xử lý (theo tài liệu được khảo sát)

| Dự án / lớp bảo vệ | Hành vi đáng tham khảo | Nguồn |
|---|---|---|
| Nextcloud | Kiểm quota cho chunked upload; có thể trả `507 Insufficient Storage`. Có giới hạn/brute-force protection ở ứng dụng và có thể ghép fail2ban ở tầng máy chủ. | [Quota](https://docs.nextcloud.com/server/latest/user_manual/en/files/quota.html), [chunking](https://docs.nextcloud.com/server/latest/developer_manual/client_apis/WebDAV/chunking.html), [brute-force](https://docs.nextcloud.com/server/latest/admin_manual/configuration_server/bruteforce_configuration.html) |
| SFTPGo | Quota dung lượng/số file theo user hoặc virtual folder; Defender dùng scoring, thời gian quan sát và ban IP tạm thời. Có metrics và event hooks. | [Defender](https://docs.sftpgo.com/latest/defender/), [features](https://docs.sftpgo.com/latest/features/), [virtual folders](https://docs.sftpgo.com/latest/virtual-folders/) |
| Gokapi | Mô hình link E2EE với expiry/ngưỡng lượt tải; mặc định yêu cầu user đăng ký để upload (không hợp với mục tiêu ẩn danh nếu áp dụng nguyên xi). | [README](https://raw.githubusercontent.com/Forceu/Gokapi/master/README.md) |
| transfer.sh | Mô hình link tạm thời, expiry theo ngày/số lượt tải; giới hạn không thay cho quota toàn ổ và chống `ENOSPC`. | [README](https://raw.githubusercontent.com/dutchcoders/transfer.sh/main/README.md) |
| Nginx | Có leaky-bucket request rate limit (`limit_req`) và giới hạn kết nối theo IP/toàn server (`limit_conn`). Đây là giới hạn lưu lượng/kết nối, không thay cho quota byte bền vững. | [limit_req](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html), [limit_conn](https://nginx.org/en/docs/http/ngx_http_limit_conn_module.html) |
| Caddy | `request_body` có thể giới hạn kích thước body và trả 413; hợp để chặn request vượt giới hạn tầng proxy, nhưng không thay cho ngân sách dung lượng upload nhiều phần. | [request_body](https://caddyserver.com/docs/caddyfile/directives/request_body) |
| AWS | Shield Standard được bao gồm tự động cho một số bảo vệ DDoS L3/L4. Không phải cơ chế quota file hay chặn hành vi tạo transfer chiếm đĩa. | [Shield pricing](https://aws.amazon.com/shield/pricing/) |

Các khác biệt giữa ứng dụng trên không nên diễn giải thành mặc định chung: mỗi ứng dụng có mô hình user, backend, quota và retention khác nhau. Dịch vụ có đăng nhập dễ áp quota theo tài khoản hơn dịch vụ chia sẻ ẩn danh.

## Kịch bản tấn công cần đánh giá

1. Một IP tạo nhiều phiên lớn rồi bỏ dở; phiên dở chiếm chỗ đến TTL.
2. Bot đổi IP nên rate limit 10/phút/IP không giới hạn được tổng số phiên.
3. Nhiều phiên hợp lệ riêng lẻ cùng vượt kiểm tra dung lượng ban đầu và tổng dữ liệu vượt chỗ trống thực.
4. Slow upload giữ slot hoặc tài nguyên quá lâu.
5. Request hợp lệ nhưng khối lượng lớn làm tăng egress/CPU/disk I/O, kể cả khi quota byte không vượt.
6. Các IP dùng chung NAT/VPN: quota theo IP quá chặt có thể phạt nhiều người dùng lành tính.

## Biện pháp ứng viên (chưa duyệt)

### 1. Ngân sách dung lượng toàn cục và reservation nguyên tử

- Đếm dữ liệu đang lưu, dung lượng còn cần của các phiên upload chưa hoàn tất và phần dự phòng hệ thống.
- Kiểm tra + đặt chỗ trong cùng thao tác nguyên tử khi tạo phiên để hai request không cùng được tính trên một lượng disk.
- Dành một budget cho transfer data nhỏ hơn dung lượng EBS để chừa không gian cho SQLite, log, metadata và hoạt động dọn dẹp.
- Khi nhận các chunk, cập nhật phần reservation còn lại; giải phóng khi finalize, hủy hoặc phiên bị dọn. Cần xét restart của process/EC2: reservation phải được khôi phục từ trạng thái persisted hoặc được dựng lại an toàn từ DB/part files.
- Khi không đủ ngân sách, từ chối upload mới sớm bằng `507`; không xóa link hợp lệ còn hạn.

**Đây là lớp cốt lõi đề xuất**, vì đổi IP không giúp vượt ngân sách toàn cục. Chi tiết budget và bảo toàn reservation qua crash/restart cần thiết kế kỹ.

### 2. Giới hạn abuse theo IP và toàn server

- Thêm trần số phiên pending/active và tổng byte reservation theo IP trong một cửa sổ thời gian; chọn ngưỡng thận trọng vì shared NAT/VPN.
- Giới hạn tổng phiên/toàn server ngoài giới hạn upload đồng thời.
- Rate limit API tạo phiên chỉ là một phần: request có thể xin phiên nhanh hơn tốc độ dọn, và bot có thể phân tán IP.
- Có thể tăng độ khó cho IP tạo phiên liên tục rồi bỏ dở, hoặc ban tạm thời dựa trên sự kiện lạm dụng rõ ràng. Chỉ bật fail2ban/firewall khi có log tin cậy và biết chính xác client IP.

### 3. TTL upload dở

- Giữ TTL hiện tại 24h để tránh xóa nhầm upload hợp lệ đang chạy chậm; cân nhắc idle TTL và absolute TTL riêng cho final.
- TTL quá ngắn có thể gây lỗi cho client mạng chậm hoặc khi resume; cần định nghĩa heartbeat/hoạt động nào gia hạn idle TTL và kiểm thử browser.
- Sweeper dọn metadata và blob phải an toàn khi request đang ghi chunk, và chạy được sau restart.

### 4. Proxy/firewall/anti-bot

- Caddy/Nginx có thể giới hạn request/body/concurrency và timeout; reverse proxy không thay quota của app.
- AWS Security Group lọc CIDR thủ công, không tự hiểu hành vi upload theo endpoint.
- CAPTCHA/Proof-of-Work có thể chỉ bật khi có dấu hiệu lạm dụng, nhưng thêm UX, client-side phức tạp và dependency bên ngoài. Chưa phải mặc định.
- WAF yêu cầu thêm kiến trúc như CloudFront/ALB/API Gateway; phải tính phí tài nguyên nền và bandwidth, không mặc định rẻ cho một EC2 nhỏ.
- Cloudflare proxy sẽ thay đổi đường benchmark trực tiếp đã chọn; không tự bật cho benchmark này.

### 5. Cảnh báo và ứng phó tiết kiệm

- Ban đầu có thể kiểm tra dung lượng sử dụng, số reservation, số 507 và số phiên stale thủ công qua SSM, không mua dịch vụ alert.
- Nếu cần alert tự động, so sánh chi phí CloudWatch metrics/alarm và luồng gửi thông báo trước khi chọn ngưỡng; cảnh báo cần tối thiểu gồm free bytes, percent used, reserved bytes, 507 count và stale cleanup count.
- Auto-expand EBS không phải lớp chống lạm dụng: có thể chỉ làm kẻ tấn công chiếm thêm dung lượng và phát sinh phí. Không bật tự động nếu chưa có trần chi phí/quy trình.

## Hướng đề xuất để quyết định cho bản final

1. Không xóa transfer hợp lệ trước hạn.
2. Làm reservation ngân sách toàn cục, nguyên tử và bền vững qua restart; đặt budget thấp hơn 38 GiB và để phần headroom được cấu hình rõ.
3. Giữ kiểm tra theo file 6 GiB và thêm trần phiên/byte pending toàn server.
4. Giữ rate limit hiện có; cân nhắc cap theo IP một cách thận trọng và theo dõi false positive trước khi ban tự động.
5. Định nghĩa TTL idle/absolute cho upload dở dựa trên trải nghiệm upload lớn; không thay 24h bằng TTL ngắn chỉ dựa trên ví dụ của dịch vụ khác.
6. Trả `507` khi hết ngân sách, dọn expired/stale theo lifecycle an toàn và log số liệu không chứa token/secret.
7. Bắt đầu với kiểm tra/ứng phó thủ công qua SSM; chỉ mua alert/WAF hoặc bật auto-expand nếu dữ liệu sử dụng và threat model chứng minh cần.

## Cần người vận hành chốt trước khi triển khai final

- Budget tối đa dành cho transfer trên ổ 38 GiB và headroom hệ thống.
- Reservation lưu trong DB hay có cách dựng lại từ trạng thái bền vững sau restart.
- Số phiên/byte pending toàn server; quota theo IP; cách xử lý shared NAT/VPN.
- Idle TTL và absolute TTL cho upload dở; hoạt động nào gia hạn idle TTL.
- Ngưỡng nào thì cảnh báo/chặn/đòi CAPTCHA; ngưỡng nào đáng trả phí cho alert/WAF/volume.
- Mức observability và cách ghi nhận client IP an toàn, đặc biệt khi thay đổi proxy.

## Trạng thái

- Đây là research note; chưa được xem là quyết định sản phẩm.
- Không sửa code, CloudFormation, DNS hoặc tài nguyên AWS trong lúc tạo ghi chú.
- Chờ hướng dẫn tiếp theo của người dùng trước khi chuyển các mục trong ghi chú thành design/plan triển khai.
