# Giai đoạn 3 — lấy mẫu thay đổi và truyền bản mã

21/12/2026, Chromium 156.0.8078.4 trên Windows, repo `f93ddc4`, CasaOS rc.4.0. Đây là bản thử riêng. Người dùng thông thường của rc.4.0 vẫn chưa có E2EE.

## 1. Chọn nén cục bộ

[Dữ liệu đo](samples.json) gồm 18 tệp, 32 part, 64 seed mỗi part. `n` là số byte gốc; `full` là số byte sau GZIP cả part; `probes` là độ dài sau GZIP mẫu cho từng seed; số 0 quy ước chạy AUTO trực tiếp nếu part ≤64 KiB. Các chiều dài được đo bằng CompressionStream trong Worker. Quyết định ở các ngưỡng được tính từ chiều dài này, không phải 2.048 lượt upload.

Mỗi part tối đa 4 MiB chia thành 32 vùng như [giai đoạn 2](../selective-32-20261221/README.md), chọn 2.048 byte liên tiếp mỗi vùng. Mỗi seed 20261221…20261284 khởi tạo `x = seed XOR ((partIndex + 1) × 0x9e3779b9)` (chỉ số từ 0, số nguyên 32 bit). Mỗi vùng cập nhật xorshift32 (trái 13, phải không dấu 17, trái 5) rồi dùng `floor((x unsigned)/2^32 × (độ dài vùng − 2048 + 1))` làm độ lệch. Seed công khai này chỉ dành cho lấy mẫu. Nén toàn phần nếu mẫu tiết kiệm ít nhất ngưỡng, chỉ giữ kết quả nhỏ hơn RAW.

| Dữ liệu | Số seed gửi nhiều byte hơn AUTO, trên 64 seed |
|---|---:|
| Ngưỡng | 1% / 5% / 10% |
| ZIP bản build | 64 / 64 / 64 (thêm 8.749 byte trên 18.587.768 byte) |
| RAR bản build, log, mixed, hidden-log, trap32 | 0 / 0 / 0 |
| marginal | 9 / 64 / 64 |
| hidden-noise | 44 / 61 / 64 |
| Log ở 3% cuối part ngẫu nhiên | 2 / 64 / 64 |
| Log ở 6% cuối | 0 / 5 / 64 |
| Log ở 10% cuối | 0 / 0 / 52 |
| Log ở 25% cuối | 0 / 0 / 0 |

`trap32` là trường hợp mẫu cố định bỏ sót log ở giai đoạn 2. Với cả 64 seed, kết quả là 81.646 byte thay vì 4.194.304 byte. Đây là kết quả trên các seed đã đo. Khi mẫu không đại diện, thuật toán vẫn có thể bỏ qua cơ hội nén. Với `marginal`, 1% kích hoạt 183/192 lần nén toàn phần, 5% kích hoạt 106/192 lần. Ngưỡng thấp ưu tiên tiết kiệm byte và tốn thêm lượt nén.

Thử lặp dãy ngẫu nhiên chu kỳ 8, 16, 24, 31, 32 và 64 KiB tới 4 MiB. Tất cả đều kích hoạt nén cả part với cả ba ngưỡng. Ở 32 và 64 KiB, mẫu ghép có vẻ dễ nén nhưng GZIP toàn phần lớn hơn bản gốc nên cuối cùng gửi RAW. Phải giữ bước so sánh độ dài sau nén.

**Đề xuất:** giữ 1% làm ứng viên khi cần giảm lưu lượng, 5% làm đối chứng. Chưa thay AUTO. Chưa đo tốc độ upload của các seed này cho ZIP/RAR qua mạng thật.

## 2. Thử truyền tệp mã hóa 1 MiB

[12 lượt](network.csv), hai mẫu × hai đường × ba lần. Cả 12 bản mã tải lại khớp từng byte và SHA-256 sau giải mã khớp bản gốc. Không có lượt lỗi. Queue trống trước và sau. Đã tạo 12 tệp `encrypted-test.bin`, yêu cầu hạn 1 ngày; chưa xác minh dọn tự động sau hạn.

| Đường | Nội dung trước mã hóa | Body PUT (byte) | PUT (ms) | Tạo → Complete (ms) | GET (ms) |
|---|---|---:|---:|---:|---:|
| LAN | Ngẫu nhiên, RAW | 1.048.605 | 66,50 | 186,71 | 63,17 |
| Tunnel | Ngẫu nhiên, RAW | 1.048.605 | 2.762,86 | 3.119,81 | 387,79 |
| LAN | Nửa ngẫu nhiên, nửa log, GZIP | 525.829 | 75,59 | 202,24 | 66,27 |
| Tunnel | Nửa ngẫu nhiên, nửa log, GZIP | 525.829 | 1.298,54 | 1.646,00 | 305,50 |

Trung vị từng cột. Seed lấy mẫu 20261221…20261223, ngưỡng 5%. Hai tệp có nội dung khác nhau; không thể suy ra mức tăng tốc do nén từ bảng này. HTTP chạy qua Python requests với phiên cho từng lượt, kiểm tra queue trước khi tính giờ. Không so trực tiếp với phép đo click → link trên trình duyệt trước đây. Không đo từ máy cách nhà 50 km. Trong một phần thời gian, phép thử cục bộ cũng chạy trên máy đo.

Hai trang Chromium riêng trong cùng một trình duyệt chạy mã thử cục bộ qua Playwright. Worker gửi nén có chọn lọc rồi dùng Web Crypto AES-256-GCM, khóa ngẫu nhiên mới mỗi lượt, IV 12 byte, tag 16 byte, một byte đánh dấu cách nén bên trong bản mã, dữ liệu xác thực cố định nhận diện phiên bản thử. Mỗi tệp chỉ có một bản ghi. Chương trình đo chuyển khóa qua bộ nhớ cục bộ tới Worker nhận. Khóa không được đưa vào HTTP, URL hay CSV. Máy chủ rc.4 nhận bản mã như một part RAW; tên chung, kích thước và thời gian còn lộ. LAN dùng HTTP và chỉ mang dữ liệu thử đã mã hóa.

Trung vị riêng lời gọi mã hóa 1,45 ms (0,7–3,2), giải mã 1,70 ms (0,9–65,2). Số liệu loại trừ tạo/nhập khóa, chuyển dữ liệu, nén, giải nén và SHA-256. Không có đối chứng hiệu năng cùng tệp tắt mã hóa. Với một mẫu RAW và một mẫu GZIP, cả sáu ca sai khóa, sửa byte cuối và cắt byte cuối đều bị từ chối trước giải nén. Đây là kiểm tra chức năng, chưa phải kiểm toán bảo mật.

## 3. Ranh giới thiết kế cho phiên bản tiếp theo

Một bản ghi trong RAM chỉ thích hợp cho bản thử nhỏ. Hướng đề xuất là mã hóa theo part độc lập sau quyết định RAW/GZIP, với định dạng có đánh giá bảo mật, giữ giới hạn số part đang xử lý. Tách mã định danh truy cập khỏi khóa đọc, mã hóa metadata chứa tên, MIME, SHA-256 gốc, số part và bảng vị trí. Xác thực phiên bản, liên kết tệp, thứ tự và điểm kết thúc trước khi công nhận dữ liệu. Phía nhận giới hạn đầu ra giải nén, ghi tuần tự và kiểm tra SHA-256 tăng dần.

Server cần xác minh bản mã, hạn dùng và quota. Retry sử dụng lại đúng bản mã; khi khôi phục phiên phải xác minh nguồn và trạng thái khóa, tránh tái sử dụng IV với cùng khóa cho lần mã hóa mới. Range/If-Range phải ánh xạ sang khối bản mã. Không hạ cấp sang bản rõ khi thiếu API. Chưa thử các chức năng này, liên kết chia sẻ khóa, tệp 10 GiB hay RAM 256 MiB. Cần HTTPS đáng tin cậy cho web; nếu bên phân phối có thể thay JavaScript, cần client được xác minh độc lập ở hai đầu.
