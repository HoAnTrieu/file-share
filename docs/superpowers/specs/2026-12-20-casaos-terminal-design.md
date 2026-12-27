# Terminal CasaOS — phương án A

CasaOS gọi `/bin/sh` nhưng rc.3.2 dùng scratch nên không mở được Terminal. Từ rc.4, dùng một image mặc định với BusyBox, không thêm tag slim hoặc cài Alpine. Hai biến thể tăng công bảo trì; Alpine thêm trình quản lý gói không cần thiết.

Cho phép `ls`, `du`, `df`, `cat`, `status` (ảnh chụp) và `dashboard` (TTY) ngay trong shell. Giữ `/transfer` làm entrypoint, `/data`, cổng 18080, healthcheck, UID/GID 65532:65532, `read_only`, `no-new-privileges` và mục tiêu 256 MiB. Không thêm SSH, quyền root, cổng hoặc dịch vụ. Shell có quyền truy cập dữ liệu như ứng dụng, chỉ cấp quyền Terminal cho quản trị viên tin cậy. Không thay đổi nén, dữ liệu hoặc triển khai lên CasaOS trong bước này.
