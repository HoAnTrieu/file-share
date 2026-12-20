# TRANSFER.EXE: nén có chọn lọc và bảo mật nội dung

Nghiên cứu ngày 20/12/2026, đối chiếu rc.4.0 (`2ba26db`). Đây là đánh giá khả thi. Chưa có triển khai E2EE, kiểm toán giao thức hay đo tốc độ của các phương án mới.

## Kết luận

Giữ Go, SQLite, hàng đợi, hạn dùng và upload theo part. Thử giảm chi phí nén trên trình duyệt trước. Để bảo vệ nội dung ngay cả khi lộ blob hay bên trung gian nhìn thấy HTTP sau TLS, cần mã hóa có xác thực trên máy gửi và giải mã trên máy nhận. Quyết định nén không được quyết định việc mã hóa.

## Đối chiếu hệ thống đang có

| Nguồn gốc | Cách họ làm | Phần phù hợp và giới hạn |
|---|---|---|
| [BorgBackup, `auto,C`](https://borgbackup.readthedocs.io/en/stable/usage/help.html) | [Nhánh 1.4](https://raw.githubusercontent.com/borgbackup/borg/1.4-maint/src/borg/compress.pyx) thử LZ4 trên cả khối. Khi tỷ lệ kích thước dưới 0,97, Borg thử bộ nén đích và so lại với LZ4. | Cần đo chi phí LZ4/WASM so với lấy mẫu bằng GZIP sẵn có. Ngưỡng của Borg áp dụng cho LZ4 trên cả khối. |
| [OpenZFS, Zstd](https://raw.githubusercontent.com/openzfs/zfs/master/module/zstd/zfs_zstd.c) | Với khối và mức nén đủ lớn, có thể thử nhanh bằng LZ4 để quyết định có nên tiếp tục. | Áp dụng nguyên tắc dừng sớm tại máy gửi. Nén trên ổ đĩa máy chủ chỉ diễn ra sau khi đã truyền dữ liệu. |
| [restic 0.20.0](https://raw.githubusercontent.com/restic/restic/v0.20.0/internal/repository/repository.go) | Với kho v2, `auto` chạy Zstd cho từng blob dữ liệu khác rỗng. | Cách này đơn giản nhưng vẫn tốn công nén ZIP. Khi so sánh phải xem điều kiện bỏ qua nén trong mã nguồn. |
| [Proton Drive, mô hình bảo mật](https://proton.me/blog/protondrive-security) | Chia nội dung thành khối tối đa 4 MB, mã hóa bằng khóa của tệp. Có thể chuyển bí mật của liên kết qua kênh riêng. | Kích thước gần với part 4 MiB của dự án. Có thể giữ đơn vị truyền này khi thử nghiệm. Tài liệu mô tả kiến trúc, chưa xác minh định dạng link hiện hành. |
| [Mozilla Send, tài liệu lịch sử](https://github.com/mozilla/send/blob/master/docs/encryption.md) | Web Crypto, AES-GCM, tách khóa nội dung, metadata và xác thực yêu cầu bằng HKDF; trình duyệt thêm bí mật vào phần sau `#`. | Phù hợp chia sẻ qua link không tài khoản. Tách quyền quản lý khỏi khóa đọc. Tránh lưu link đầy đủ vào localStorage theo mẫu cũ. |
| [Bitwarden Send](https://bitwarden.com/help/send-encryption/) | Fragment chứa ID và khóa Send, trình duyệt sử dụng cục bộ. | [Fragment](https://developer.mozilla.org/en-US/docs/Web/URI/Reference/Fragment) không đi trong yêu cầu HTTP ban đầu. JavaScript vẫn đọc được, link đầy đủ và QR tương đương quyền đọc nếu không có lớp kiểm soát khác. |
| [Cryptomator](https://docs.cryptomator.org/security/vault/) | Khóa riêng mỗi tệp. Khối AES-GCM tối đa 32 KiB nội dung; xác thực cả số thứ tự và liên hệ với đầu tệp. | Học cách gắn khối với tệp và vị trí. Không cần gửi một HTTP PUT cho từng khối mật mã. |
| [Google Tink Streaming AEAD](https://developers.google.com/tink/streaming-aead) | Phân đoạn có xác thực vị trí, đọc một phần được; thay đổi nội dung đòi hỏi mã hóa lại luồng. | Mô hình tham khảo cho tải tiếp. Chưa xác minh có thư viện tương thích trình duyệt và cách ghi song song phù hợp. |
| [libsodium secretstream](https://doc.libsodium.org/secret-key_cryptography/secretstream) | Trạng thái tuần tự, kiểm tra từng bản tin và dấu kết thúc. | Hữu ích cho luồng đọc liên tục; một luồng duy nhất không thuận tiện để nhảy thẳng vào giữa tệp hay phục hồi ngoài thứ tự. |
| [tus 1.0](https://tus.io/protocols/resumable-upload) | HEAD báo vị trí đã nhận, PATCH tiếp tục, 409 khi lệch; hỗ trợ ghép các upload song song. | Giữ API part hiện tại và đối chiếu trạng thái đã ghi khi mất phản hồi. Offset đơn lẻ không mô tả được các part còn khuyết. |

## Vì sao ZIP đáng thử trước

Đối chứng trên Chromium qua Tunnel ngày 20/12/2026 cho thấy cần giữ khả năng nén log. Với cùng 1 MiB log, hai lần RAW mất 21,017 và 20,805 giây; hai lần AUTO mất 2,866 và 2,149 giây, chỉ gửi 133.767 byte mỗi lần. RAW được mô phỏng bằng cách tắt CompressionStream trên trang thử. Mẫu nhỏ này chỉ phản ánh đường truyền và tệp đã đo.

Trong ảnh ZIP, 22 part đã xác nhận tiết kiệm 497.600 / 92.274.688 byte ≈ 0,54%. Tại 20 MiB/s, lượng tiết kiệm đó tương ứng khoảng 24 ms truyền lý tưởng; tại 50 KiB/s là 9,72 s. Đây là hai kịch bản minh họa, chưa trừ chi phí xử lý và phần công việc chạy chồng lấn. 18 part GZIP không đồng nghĩa hiệu quả cao. Không suy ra toàn bộ tệp từ ảnh giữa phiên.

`web/app.js` (`encodePart`, `uploadAll`) hiện thử nén hết mỗi part 4 MiB trên tối đa ba tác vụ bất đồng bộ. Các tác vụ này không phải ba Web Worker. Tăng ngưỡng sau khi nén xong vẫn tốn chi phí nén. Số tốc độ trên giao diện tính theo byte gốc và thời gian đã qua, không tương đương lưu lượng tức thời của cả Edge. Ảnh cũ BM-22 chưa xác nhận đúng rc.3.3. Benchmark Python nén tuần tự không đo đường chạy thực của Edge.

**Phương án thử:** so sánh RAW, AUTO hiện tại, AUTO lấy tổng 64 KiB rải đầu/giữa/cuối mỗi part rồi quyết định có nén toàn part. So sánh ngưỡng 1%, 5%, 10% như tham số thử nghiệm. Mẫu có thể bỏ sót dữ liệu dễ nén; kiểm tra lại độ dài sau nén. Với file nhỏ tránh nén hai lần. Thử Web Worker với bộ đệm chuyển quyền sở hữu và giới hạn số part chờ; chỉ giữ nếu cải thiện phản hồi hoặc thời gian hoàn tất. Chưa có lý do đổi toàn bộ sang Zstd/Brotli.

## Ba lựa chọn bảo vệ dữ liệu

1. TLS + nén tối ưu: ít thay đổi, giữ tải trực tiếp. Server và điểm kết thúc TLS có thể đọc nội dung.
2. **Đề xuất cho web:** mã hóa đầu cuối (E2EE) mỗi tệp, có xác thực từng phần. Dùng định dạng và thư viện đã được đánh giá, khảo sát Web Crypto AES-GCM cho khả năng tương thích. Cần đánh giá độc lập cách đóng gói và quản lý khóa trước khi phát hành. Giữ HTTPS. Trình duyệt phải tin được mã ứng dụng tải về.
3. Nếu cần chống cả bên có thể thay JavaScript đang phân phối: client cài đặt ký số, kiểm tra chữ ký qua nguồn độc lập ở cả hai đầu. Phải chịu chi phí cài đặt, cập nhật và hỗ trợ thiết bị.

Với lựa chọn 2, tạo link tại client từ ID và bí mật riêng. Có thể tách bí mật gửi qua kênh đã xác thực khác nếu lo lộ cả link. Không ghi khóa vào query, API, log, phân tích hay báo lỗi. Mất bí mật và không còn bản sao thì không thể phục hồi. Ai có khóa đối xứng không mặc nhiên được xác minh là người gửi. Kích thước và thời điểm truyền vẫn lộ; tránh nén bí mật chung với nội dung do bên khác kiểm soát.

### Những thay đổi bắt buộc nếu chọn E2EE

- **Gửi:** đọc có giới hạn → nén nếu có lợi → mã hóa và xác thực cả RAW lẫn GZIP → PUT. Không tự chuyển sang bản rõ khi thiếu Web Crypto. LAN qua HTTP thông thường cần HTTPS đáng tin cậy. [Web Crypto](https://developer.mozilla.org/en-US/docs/Web/API/SubtleCrypto/encrypt) và [Compression Streams](https://developer.mozilla.org/en-US/docs/Web/API/Compression_Streams_API) hỗ trợ Worker.
- **Lưu:** `internal/httpx/server.go` đang giải nén khi PUT, Complete và GET. Cần phiên bản giao thức riêng lưu bản mã, giới hạn kích thước, kiểm tra đủ part, checksum bản mã, hạn dùng và quota. Server không thể tự xác minh SHA-256 bản rõ. Không công khai tên tệp, MIME và hash gốc trong API, dashboard hay ETag. Gói metadata mã hóa, xác thực phải ràng buộc phiên bản, tệp, thứ tự, kích thước, cách nén, số part và điểm kết thúc. Dữ liệu liên kết của AEAD chỉ được xác thực, không được giữ bí mật.
- **Retry và resume:** gửi lại đúng bản mã đã tạo. Sau mất ACK đối chiếu mã băm bản mã đã ghi. Không dùng lại [IV với cùng khóa](https://developer.mozilla.org/en-US/docs/Web/API/AesGcmParams) cho lần mã hóa mới. `pendingUpload` chỉ đối chiếu tên, cỡ, loại và thời gian sửa nên chưa đủ. Sau reload phải xác minh nội dung nguồn và khôi phục trạng thái khóa an toàn; nếu không chắc, bắt đầu phiên và khóa mới. Không nối phiên dựa riêng vào metadata.
- **Nhận:** `web/app_download.js` hiện dùng Range theo byte gốc hoặc giao tải trực tiếp cho trình duyệt. Khi có E2EE cần lấy đủ khối bản mã theo bảng vị trí được xác thực, kiểm tra rồi giải mã, giới hạn đầu ra giải nén, cắt đúng khoảng và ghi tuần tự. ETag theo phiên bản bản mã bất biến. Chỉ báo hoàn tất sau khi kiểm tra toàn vẹn. [digest](https://developer.mozilla.org/en-US/docs/Web/API/SubtleCrypto/digest) không hỗ trợ băm tăng dần; tệp 10 GiB cần thư viện băm tuần tự nếu giữ SHA-256 toàn tệp. [showSaveFilePicker](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker) chưa phổ biến trên mọi trình duyệt. Cần kiểm chứng đầu ra streaming thay thế, hoặc giới hạn rõ thiết bị/cỡ tệp. Không gom cả tệp lớn vào RAM hay đưa khóa về server để tải trực tiếp.

## Cách ra quyết định

Đo tại máy 50 km, cùng Edge, cùng tệp và SHA-256, cùng hostname, giới hạn 3 PUT, đảo thứ tự và lặp ít nhất 5 lần mỗi điều kiện. Dùng ZIP, RAR, log, hỗn hợp. Ghi thời gian click đến link, CPU, RAM, tổng byte PUT kể cả retry, thời gian nén, khoảng trống giữa PUT, Complete, download và SHA-256. Báo trung vị, khoảng dao động và lượt không hoàn tất. Đo LAN và Tunnel riêng. Nếu RAW cũng chậm và không có khoảng trống chờ xử lý, điều tra đường mạng trước. Nếu RAW nhanh và AUTO chờ nén kéo dài, ưu tiên chọn lọc nén. Đo thêm E2EE bật/tắt độc lập sau khi có bản thử an toàn.

Trước khi cho dùng E2EE: thử sai khóa, mất part, tráo thứ tự, thay metadata, cắt đuôi, mất ACK, hai tab, restart, đổi file cùng tên/cỡ, thiết bị thiếu API, vượt hạn mức, link/QR và log. Kiểm tra bộ nhớ ở giới hạn máy chủ 256 MiB và riêng trên máy nhận. Không suy ra khả năng chống sửa mã web chỉ từ các thử nghiệm này.
