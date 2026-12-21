# TRANSFER.EXE — Lộ trình và nhật ký điều tra

**rc.4.0 local candidate — 20/12/2026:** Universal per-part compression and BusyBox CasaOS Terminal implemented on branch `release/2.0.0-rc.4`. `COMPRESS=auto` is the default example; `off` forces RAW, `force` forces GZIP. Fresh rc.4 storage is intentional; pre-rc.4 volumes/links are not migrated. Mixed RAW/GZIP resume, SHA-256, Range, Docker 256 MiB health, non-root `/bin/sh`, `status` and `dashboard` passed isolated tests. No Docker Hub publication or CasaOS production deployment.

**rc.3.3 — 20/12/2026:** UI upload hiển thị byte đang truyền (không đếm trùng retry), tốc độ gần thời gian thực, trạng thái `UPLOADING/VERIFYING/DONE`, retry; status probe nhận phần đã commit dù response bị mất. Giữ nguyên chunk/server, chưa tuyên bố sửa nghẽn ISP/Tunnel. Docker Hub digest `sha256:aa821d0d9473ce79f0365b94ff4b037b2006724e9b411efd4088ab22975bb64c`; Compose CasaOS đã trỏ tag này. Test `go test ./...`, `go vet ./...`, recovery browser, filename và queue reload đạt; Docker 256 MiB health/dashboard đạt. Chưa triển khai CasaOS thật.

**20/12 14:07–14:14 — [sau khi chủ máy báo restart transfer](docs/benchmarks/rc32-post-transfer-20261220/README.md):** 12 MiB LAN 2,842 s, Tunnel 1/2/3 luồng 78,93/101,10/99,14 KiB/s. SHA khớp 4/4. Không phục hồi upload sau hai lần restart riêng. Ưu tiên đối chứng cùng máy, cùng tệp, khác mạng thay vì xóa volume.

**20/12 13:50–13:58 — [BM-24–27 sau restart cloudflared do chủ máy báo](docs/benchmarks/rc32-post-cloudflared-20261220/README.md):** Tunnel 12 MiB UP 1/2/3 luồng 90,71/69,95/81,99 KiB/s, GET 22,51–25,81 MiB/s. Không phục hồi tốc độ gửi. LAN 3 luồng 2,910 s, 4/4 hash khớp. CasaOS Viettel, máy BM-22 VNPT, điện thoại BM-23 Viettel. Chưa xác định nguyên nhân theo ISP.

**BM-23 — [điện thoại Viettel 5G](docs/benchmarks/rc32-diagnostic-20261220/README.md):** 4,6 MB, UP 9,2 KB/s (2/2), DOWN 4,1 MB/s. Người dùng xác nhận chờ lâu khi gửi, tải về nhanh. Chưa xác định nguyên nhân hay xác nhận toàn bộ hostname.

**BM-22 — [máy khác ISP cách khoảng 50 km](docs/benchmarks/rc32-diagnostic-20261220/README.md):** ảnh giữa phiên 212,1 MB, UP 20,3 MB/s (26/54), DOWN 18,3 MB/s (68,0 MB). Chưa xác nhận cùng đường Tunnel hoặc cùng thời điểm. Hoãn restart; đối chứng cùng máy/tệp qua hai mạng.

**20/12 — [Mạng sau BM-21](docs/benchmarks/rc32-diagnostic-20261220/README.md):** MySpeed 24/24 thành công, DOWN host thấp nhất 303,84 Mbps, không đo tuyến tới Cloudflare. Connector host mode, log QUIC/SIN, 18 `context canceled` chưa có tương quan theo giờ. `cdc_ncm` đếm phát theo timer, không suy ra lỗi. Tiếp theo đối chứng cùng client qua mạng khác, giữ nguyên server.

**20/12 12:54 UTC+7 — [CasaOS sau BM-21](docs/benchmarks/rc32-diagnostic-20261220/README.md):** uptime ứng dụng 9h19m09s, restart 0, không OOM. Từ T0, tổng đọc body +1.461,165 s, ghi tệp +13,706 s, DOWN +348 MiB đúng các lượt thành công. Chưa có bằng chứng cạn tài nguyên. Phân biệt hết vé và timeout đọc. Ưu tiên đối chứng mạng ngoài LAN trước restart hoặc sửa code.

**20/12/2026 12:49–12:54 UTC+7 — BM-21:** [Tắt QUIC phía Chromium](docs/benchmarks/rc32-diagnostic-20261220/README.md) không phục hồi upload Tunnel 12 MiB. 6 XHR status 0, 3 chưa kết thúc khi hết 240 s chờ link. Không xác nhận được HTTP/2 hay nguyên nhân lỗi. Hai hàng đã trống. Không đổi server.

**20/12/2026 12:41–12:49 UTC+7 — [chẩn đoán số luồng](docs/benchmarks/rc32-diagnostic-20261220/README.md):** cùng 12 MiB, Tunnel h3 1/2/3 luồng lần lượt 169,435/164,687/162,122 giây, LAN 3 luồng 3,017 giây. Cả bốn SHA khớp. Giảm luồng không khôi phục tốc độ. Cần đối chiếu giao thức phía trình duyệt và số liệu CasaOS trước khi sửa.

**20/12/2026 11:56–12:13 UTC+7 — [đo lại sau khoảng 8h17 từ T0](docs/benchmarks/rc32-auto-20261220-1156/README.md):** hai lượt UP Tunnel 100 MiB chưa xong sau 240 s (RAW 3/25, GZIP 6/25 phần nhận 204). GZIP vẫn có tiến độ. UP LAN RAW 4,575 rồi 11,832 MiB/s; GET RAW Tunnel riêng 20,272 MiB/s. Ba lượt hoàn tất khớp SHA. Không restart hay sửa ứng dụng. Chưa xác nhận uptime CasaOS. Soak Docker cục bộ riêng bị hủy khi môi trường chạy lệnh khởi động lại, chỉ có 4 mẫu tới phút 45, không dùng làm kết quả 120 giờ.

**Sau benchmark AUTO:** [Đối chiếu dashboard tại uptime 8m29s](docs/benchmarks/rc32-auto-20261220/README.md). Hai bộ đếm UP đều cao hơn mẫu 1.458.085 byte, chênh lệch do nén khớp 103.447.300 byte. Không timeout hay restart. Yêu cầu bản sau: hỗ trợ Terminal CasaOS gọi `/bin/sh` mà không cần root; rc.3.2 `FROM scratch` không có shell. Đề xuất tag CasaOS riêng, chưa phát hành.

**20/12/2026 03:39–03:41 UTC+7 — [rc.3.2 AUTO trên CasaOS](docs/benchmarks/rc32-auto-20261220/README.md):** Chromium qua LAN và tunnel, 4 × 100 MiB, 100 PUT 204 không retry, 4 GET 200, SHA-256 khớp, hàng đợi trống trước/sau. 400 MiB nguồn → 301,345 MiB body PUT. Mẫu lặp giảm 49,328% nhưng thời gian upload tunnel 18,227 s so với 17,955 s mẫu ngẫu nhiên; không phải phép thử cùng mẫu auto/off hoặc kiểm tra uptime dài hạn.

**20/12/2026 — rc.3.2:** [x] test treo PUT/đặt lượt, phục hồi GET · [x] watchdog và chẩn đoán · [x] Go, race, Chromium, Docker 256 MiB · [x] phát hành tag riêng · [ ] kết quả 24–120 giờ.

Docker Hub `hoantrieu/file-transfer-exe:2.0.0-rc.3.2` linux/amd64, digest index `sha256:4407c770c1385da987b56480fbc1e9c2cacf473ef30288d16086143c82977745` đã đối chiếu registry. Không đổi tag cũ hay CasaOS. Chromium: PUT qua XHR hủy sau 45 s không có tiến độ, tối đa 5 lần gửi mỗi phần; JSON đặt lượt download 15 s. Luồng download đã có timeout 45 s mỗi lần đọc và server có deadline ghi 60 s. Native download do trình duyệt quản lý. Dashboard thêm tổng thời gian đọc body/ghi phản hồi và số timeout upload; không phải tốc độ mạng thuần.

Test chặn PUT trước sửa không hiện shareCard; sau sửa thử lại thành công và đặt lượt download bị treo trả quyền điều khiển (rút ngắn timer trong test). `go test ./...`, `go test -race ./...`, `go vet ./...`, recovery_browser, queue_reload, queue_upload, queue_download đạt. Các lần thử ban đầu gặp container WSL thoát và rate limit khi dùng chung server; chạy lại container foreground riêng đạt FIFO 3 người mỗi chiều, 6 hash khớp, 96 MiB mỗi chiều, đọc body 513 ms, ghi phản hồi 623 ms, hàng đợi trống. Không so sánh trực tiếp với tunnel.

Đã chạy smoke `tests/soak_rc32.py` (16 MiB, SHA-256 khớp) và khởi chạy nền `python tests/soak_rc32.py docs/benchmarks/rc32-soak-20261220`. Docker loopback 256 MiB, mẫu 16 MiB qua API raw 3 luồng mỗi 15 phút, 481 mẫu dự kiến, hạn dữ liệu 1 ngày. `samples.csv` dùng UTC, `dashboard.log` theo từng mẫu. Dừng nếu lỗi hoặc trễ lịch >120 s. Cần máy/WSL và phiên chạy liên tục; chưa có kết luận dài hạn.

**Giai đoạn thử cục bộ rc.3.2:** [x] tái hiện bằng test · [x] giới hạn đọc khi đứng và gia hạn theo byte · [x] kiểm tra retry/Cancel · [x] chạy bộ test.

`TestIdlePartTimeoutCanRetry` trước sửa: 400, hạn đọc còn gần 5 phút. Nay raw và gzip dùng chung hạn 35 giây mỗi lần đọc, trần 5 phút/phần; thay ticker bằng gia hạn khi đọc được byte, tối đa mỗi 20 giây. Thử TCP thật trên localhost: PUT 1 MiB chỉ gửi 1 byte, nhận HTTP 408 sau 35,0 s; gửi lại cùng vé 204, complete 200. Chromium Cancel đạt; `go test ./...`, `go vet ./...`, `go test -race ./internal/httpx ./internal/queue` đạt. Chưa đo lại qua tunnel, chưa xử lý trường hợp treo trước khi request tới server hoặc xác minh suy giảm sau 24–120 giờ.

**Mốc trước:** 20/12/2026 · đã phát hành Docker `2.0.0-rc.3.1` (mã `bf76752`) và thử qua tunnel HTTPS thật.

**Benchmark 02:36–02:40 UTC+7:** [Báo cáo 7 lượt](docs/benchmarks/rc31-20261220/README.md) · [CSV](docs/benchmarks/rc31-20261220/runs.csv) · [Nhật ký request](docs/benchmarks/rc31-20261220/events.jsonl). 600 MiB mỗi chiều dữ liệu hữu ích; 7/7 khớp SHA-256. LAN/tunnel mặc định 100 MiB: upload 11,70/3,94 MiB/s, download 66,85/14,99 MiB/s. Phục hồi thành công khi chủ động ngắt PUT và luồng GET trong Chromium. Chưa kết luận về uptime; giữ 3 luồng để đối chứng lần sau.

**Mốc CasaOS do người dùng cung cấp, 20/12/2026:** host chạy 21 ngày 17 giờ, tiến trình chỉ 24 phút, restart 0, OOMKilled=false. Lúc rảnh: CPU 0,02%, Docker 5,348 MiB / 7,616 GiB (không thấy giới hạn 256 MiB), heap 472 KiB, 10 goroutine, SQLite/WAL 404/160 KiB. UP và DOWN mỗi chiều 22.020.108 byte, đúng tổng hai mẫu thử. Tổng ms: chờ 0, ghi 1.363, xác minh 225, dọn 247 (1 lần), retry/ngắt 0. PSI I/O host full avg10/60/300 = 0,20/0,43/0,42%. Chưa biết mount thật của /data trong container; chưa quy được thời gian ghi cho từng tệp. Cần so sánh cùng tệp LAN/tunnel và chụp số liệu khi chậm trước khi restart, không xóa dữ liệu.

**Thử qua tunnel:** Chromium nhận HTTP 200, health `ok` đúng rc.3.1. Giữ PUT của A tại trình duyệt; B reload, C hủy, D đóng tab lần lượt ở vị trí 2. Sau mỗi lần server còn A và 0 người chờ; B không báo chọn lại file. Tệp ngẫu nhiên 5.242.892 byte: từ lúc cho PUT chạy đến khi hiện liên kết 2,354 s; tải vào OPFS 0,734 s, SHA-256 khớp. Hai hàng trống sau thử. Bốn yêu cầu xóa phiên thử trả 401 (cần quyền quản trị); đã chọn hạn 1 ngày. Không phải phép đo tốc độ dài hạn hoặc thử mất mạng thật.

**Lưu trữ CasaOS:** host `/DATA/AppData/transfer-exe/data` → container `/data` qua `fuse.mergerfs`. Nhánh SSD không có thư mục ứng dụng; nhánh HDD sdb1 ext4 chứa 7,6 GiB blobs, SQLite 404 KiB, WAL 161 KiB, tổng 1.941 tệp. RAM available 4,7 GiB; swap dùng 684 MiB trên host, không chứng minh đang swap liên tục. PSI full 10/60/300 s: 0,62/0,52/0,38%. Memory=8177844224 B, MemorySwap=16355688448 B, cổng 18080.

**Đối chứng LAN/tunnel rc.3.1:** Chromium, cùng mẫu ngẫu nhiên 16 MiB, 4 upload qua UI (hạn 1 ngày), 4 GET không cache cùng ID đầu bằng fetch vào RAM, SHA-256 đều khớp. Theo thứ tự LAN/Tunnel/Tunnel/LAN: upload từ click đến link 2058/8846/6080/2198 ms; GET 260/1152/1098/251 ms. PUT 4 MiB LAN 110–187 ms, tunnel 1694–6225 ms; complete 169–197 và 283–303 ms. Hai hàng về 0. Chênh lệch lớn theo đường truyền trong mẫu ngắn, chưa xác định thành phần mạng cụ thể hay nguyên nhân sau nhiều ngày. Không đổi volume hoặc restart. Lặp lại khi chậm, lấy dashboard trước/sau.

**Kiểm tra chậm sau nhiều ngày (rc.3.1):** chưa xác nhận đã khắc phục. Một mẫu Chromium qua tunnel với 16 MiB ngẫu nhiên, hạn 1 ngày: từ click đến link 10,452 s (1,53 MiB/s, gồm hoàn tất), POST complete 275 ms, click tải đến ghi xong 1,116 s (14,34 MiB/s), SHA-256 khớp, hàng đợi trống trước/sau. Thiếu mẫu LAN cùng thời điểm. Không suy ra nguyên nhân từ một mẫu.

**Đối chứng riêng trên Docker cục bộ 256 MiB:** A gửi 1 KiB rồi ngừng 65 s trong PUT 1 MiB. B vẫn chờ, health vẫn ok; gửi nốt thành công, B được cấp lượt. `uploadPart` gia hạn mỗi 20 s không dựa vào tiến độ, deadline đọc 5 phút; phía web PUT chưa đặt timeout riêng. Có thể gây chờ khi kết nối đứng, không chứng minh nguyên nhân chậm sau nhiều ngày. Chưa đổi mã hoặc cấu hình máy chủ.

**Ưu tiên sau rc.3:** xử lý reload, hủy và kiểm tra kết nối của vé chờ.

- [x] Docker rc.3: A giữ chỗ, B và C chờ. B reload, server vẫn ghi 2 người chờ và B thấy `RESUME: RESELECT THE SAME FILE` dù chưa gửi dữ liệu. Test đồng hồ giả xác nhận B mất kết nối được đôn lên vẫn chặn C sau hạn 20 giây ở cả hai hàng.
- [x] Khi rời trang, gửi DELETE keepalive cho vé upload hoặc vé download đang chờ; chỉ nhắc tiếp tục nếu có phần đã lưu. Poll 2,5 giây, hủy truy vấn treo sau 6 giây. Khi đôn lượt chưa có xác nhận, giữ hạn 20 giây từ lần liên lạc cuối thay vì tự gia hạn thêm 30/60 giây. Không thay đổi lease của luồng đang truyền.
- [x] Kiểm tra cục bộ `transfer-queue-local` 256 MiB: B reload còn 1 người chờ, C tiến lên; đóng tab, hủy, reload hàng tải xuống đều trả đúng vé. Reload sau phần 1/2 chỉ gửi lại phần 2. Go, race, vet, recovery đạt. Ba bài Chromium queue chạy đồng thời bị timeout, chạy riêng từng bài đều đạt.
- [x] Phát hành `hoantrieu/file-transfer-exe:2.0.0-rc.3.1` (`linux/amd64`), digest Docker Hub `sha256:88e08b32b52a1ad51574a2515cbf14dd616a87bc9cc4c3b92e2a5e330198eb7a`. Đã chạy lại `queue_reload_e2e.js`, healthcheck và `/api/healthz` trên image 256 MiB. Digest rc.3 không đổi.

**Bước tiếp theo:** đo trên máy chủ thật khi còn nhanh và khi bắt đầu chậm, trước khi khởi động lại. So sánh thời gian chờ I/O, thời gian PUT, mã lỗi và số lượt tải với cùng một tệp. Chưa chạy thử nghiệm nhiều ngày hoặc thay đổi hạn mức RAM trên CasaOS.

**Mục tiêu:** xác định vì sao tải xuống bị đứt giữa chừng và tốc độ thay đổi sau nhiều ngày chạy; sau đó đánh giá nén cho mọi loại tệp.

**Docker Hub:** `hoantrieu/file-transfer-exe:2.0.0-rc.3` · `linux/amd64` · digest `sha256:52a17bde2c2f5884dbc2b7dc2a445d4b8075e74570b1aaa8f69cd8efe93e24a5`. Đã đối chiếu digest, chạy `--pull=always` ở 256 MiB, healthcheck đạt và `/api/healthz` trả `ok` đúng phiên bản. Digest rc.2 không đổi. Chưa thay đổi CasaOS hoặc tunnel.

**Kiến trúc kiểm tra:** Chromium → proxy thử nghiệm trên loopback → container Go/SQLite. Đối chiếu phía trình duyệt với `/api/queue/status`, phản hồi HTTP và SHA-256. Máy ngoài mạng và Cloudflare Tunnel thật là phép kiểm tra riêng.

## Dữ kiện ban đầu

Người dùng thử trên cùng một máy ngoài mạng, khác ISP với máy chủ. Hai lần lỗi xảy ra **khi đã tải được một phần**. Đơn vị theo giao diện người dùng báo lại.

| Trạng thái | Tệp | `COMPRESS` | Upload | Download |
|---|---|---|---:|---:|
| Trước cài lại, máy chủ đã chạy khoảng 5 ngày | ZIP 616,8 MB | `off` | 1,1 MB/s | 2 lần đứt, 1 lần đạt 17,6 MB/s |
| Sau cài mới | PK 2,7 GB | `off` | 13,6 MB/s | 17,2 MB/s |
| Sau cài mới | ZIP 2 GB | `auto` | 19,5 MB/s | 11,6 MB/s |

Tệp, thời điểm và trạng thái cài đặt thay đổi giữa các lần đo. Chưa xác định nguyên nhân hoặc tỷ lệ nén thực tế. Không dùng mốc tốc độ cũ làm tiêu chí đạt.

## Lộ trình

### 1. Điều tra trên `rc.2`

- [x] Xác nhận phiên bản và nguồn dữ liệu; tách lỗi mở `/bin/sh` khỏi đường truyền. Image `scratch` không có shell; dashboard chạy bằng `/transfer --dashboard-once`.
- [x] Đối chứng tải bình thường và ngắt luồng giữa một phần 4 MiB. Đếm số GET, vị trí dừng, dữ liệu được lưu và lượt còn giữ.
- [x] Yêu cầu lại phần thiếu bằng `Range`. Kiểm tra `206`, `Content-Range`, SHA-256 sau ghép và thời điểm giải phóng lượt.
- [x] Đối chiếu tải đủ, ngắt kết nối và tải tiếp với một người thứ hai chờ lượt. Phân biệt chờ hữu hạn và lượt bị rò rỉ.
- [x] Kiểm tra `off` và `auto` trên cùng dữ liệu có thể nén và ZIP; ghi số byte PUT và phương thức thực tế.
- [x] So sánh hai GET đồng thời khi trùng và khác `User-Agent`. Xác nhận việc giải phóng lượt dùng chung quá sớm.
- [x] Kiểm tra ngắn hạn việc tích lũy tài nguyên và ảnh hưởng của giới hạn RAM. Thử 24–120 giờ thuộc giai đoạn 4.
- [x] Tổng hợp nguyên nhân đã tái hiện, giả thuyết còn mở và đề xuất ưu tiên.

### 2. `2.0.0-rc.3` — độ ổn định và chẩn đoán

- [x] Chromium/OPFS: ngắt tại byte 4.194.304 và 4.206.649, tải tiếp từ byte đã ghi, xác minh `ETag`, `206`, `Content-Range`, SHA-256 từng phần khi có. `202` xếp hàng lại; `200` khi nối, `416`, sai phạm vi, sai nội dung hoặc đổi ETag đều hủy ghi. Giữ tải gốc cho trình duyệt thiếu trình chọn tệp.
- [x] Kiểm thử Go: cùng IP, User-Agent và tệp, B nhận `202` khi A giữ vé; hủy B giữ nguyên A. GET dùng `?ticket=` để nhận chỗ; GET trực tiếp được cấp vé mới. Mỗi phản hồi kể cả Range trả chỗ ngay; tải tiếp sau ngắt có thể phải chờ lại theo FIFO. `If-Range` sai trả toàn tệp.
- [x] `web/app.js`: cả ba PUT đang chờ đều nhận tín hiệu hủy; tải lại cùng tệp hoàn thành. PUT gửi vé đã hủy nhận `409`, không giữ chỗ hoặc ghi phần mới.
- [x] `internal/status`, `internal/dashboard`: bộ đếm cộng dồn theo tiến trình, không thêm thông tin nhận dạng vào số đo. Ghi số byte nội dung HTTP tại ứng dụng, thời gian chờ của vé được đôn lên, thời gian gọi ghi tệp, đọc/xác minh, dọn dẹp, retry do client báo và lỗi truyền xuống thấy tại server. Heap Go, goroutine, SQLite/WAL đọc khi xem dashboard.
- [x] Chromium, đối chiếu SHA-256, `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go vet ./...` đạt trên Windows. Linux: biên dịch/vet SQLite từng bị dừng với giới hạn 256 MiB. Kiểm thử và vet đạt ở 1 GiB; chạy lại `go test -count=1 -p 1 ./...` với cache build, `GOMAXPROCS=2`, `GOMEMLIMIT=150MiB`, container 256 MiB đạt. Giữ nguyên cấu hình RAM ứng dụng.

**Kết quả 20/12:** proxy ngắt tại 5 MiB; Chromium yêu cầu `bytes=4194304-`, lưu đủ 9.437.201 byte và khớp SHA-256. Máy chủ có thể ghi xong trước khi proxy ngắt, nên số lỗi trên dashboard có thể bằng 0 dù client phải thử lại. Giới hạn 5 lần thử lại trong cùng tab; không khôi phục sau đóng trang. Tệp cũ thiếu ETag vẫn tải bình thường nhưng không tự nối khi đã ghi dở.

**Sau rà soát:** tái hiện một lần tải bị tính hai lượt khi nối. Máy chủ cấp mã dùng một lần cho lần nối có tiến độ, đúng tệp và ETag; không tin header tự khai retry để bỏ qua hạn mức. Lưu tối đa 1.024 mã trong RAM, hết hạn sau 15 phút kể từ khi kết thúc phản hồi; khởi động lại làm mất mã. GET mới từ đầu hoặc tải gốc vẫn tính riêng. HTTP LAN thiếu Web Crypto dùng trình tải gốc. Giữ một lần đầu + tối đa năm lần thử lại; `409` có thể do luồng trước chưa đóng, lỗi metadata `500` dừng ngay.

Hai bài kiểm thử hàng đợi ban đầu phụ thuộc vào độ trễ giả lập: lượt đầu xong trước khi cả hai lượt sau cùng chờ. Đã giữ vé đầu đến khi quan sát đúng hạng 2/3; cả hai bài đạt và cả 6 tệp khớp SHA-256. Tên dài đạt ở 320/360/390/768 px, gzip và tải gốc đạt. Ba container 256 MiB đều healthy, không OOM tại thời điểm đo.

### 3. `2.0.0-rc.4` — nén mọi định dạng (đề xuất)

- [ ] Giữ `off`. Với `auto`, thử nén từng phần cho mọi MIME, chỉ gửi dạng nén khi có lợi. Với `force`, nén mọi phần và báo rõ nếu client thiếu hỗ trợ.
- [ ] Kiểm tra `web/app.js`, `internal/httpx/server.go`, `internal/storage/storage.go`: hỗ trợ phần raw/gzip xen kẽ, đọc được dữ liệu cũ, giới hạn kích thước giải nén và tiếp tục phiên sau khi đổi cấu hình.
- [ ] Đánh giá nén khi tải xuống riêng với tải tiếp theo byte gốc. Đo CPU, dung lượng truyền và SHA-256 trên ZIP, video, ảnh, văn bản, tệp hỗn hợp và tệp không có đuôi.

### 4. `2.0.0-rc.5` → `2.0.0` — kiểm chứng dài hạn

- [ ] Dùng cùng tệp, cùng máy, cùng phiên bản; so sánh LAN và tunnel, mỗi cấu hình ít nhất 3 lần. Ghi trung vị, số lần lỗi và thời gian từ bấm tải đến khi hoàn tất.
- [ ] Đo tại 0/24/48/72/120 giờ. Khi chậm, ghi trạng thái trước khi khởi động lại. Chỉ thay đổi từng yếu tố khi được phép: ứng dụng giữ nguyên `/data`, sau đó mới xét `cloudflared` riêng.
- [ ] Chỉ đề xuất bản ổn định khi đã kiểm tra tính toàn vẹn, hàng đợi, tài nguyên, tương thích dữ liệu cũ, sao lưu và khôi phục.

## Nhật ký bằng chứng

| Mốc (UTC+7) | Phép kiểm tra | Kết quả và giới hạn |
|---|---|---|
| 18/12 23:02 | Kiểm tra image cục bộ trong Ubuntu 22.04 WSL | Linux/amd64 `hoantrieu/file-transfer-exe:2.0.0-rc.2`, digest `sha256:e2aac363924d64dc1450876daef0bddee282b34edae15fc435433a11d3c0bd54`. Mã nguồn có thay đổi chưa commit so với `a639467`, nên dùng image đã phát hành để đo. |
| 18/12 23:05 | `go test -race -count=1 ./internal/queue ./internal/httpx ./internal/storage` | Cả ba gói đạt. Không bao gồm kết nối qua tunnel thật. |
| 18/12 23:05 | Chromium, `off`, ZIP 11.946.128 byte, proxy ngắt sau 5 MiB trong phần thứ hai | Đối chứng: lưu đủ, SHA-256 khớp. Khi bị ngắt: `ERR_CONTENT_LENGTH_MISMATCH`, 1 GET, đã ghi tạm 4.194.304 byte rồi hủy, tệp đích 0 byte, báo `DOWNLOAD FAILED - TRY AGAIN`. Queue ngay sau lỗi: 0 đang tải, 0 chờ. Chỉ thay hộp thoại chọn tệp bằng tệp riêng của Chromium (OPFS); dùng luồng ghi thật. |
| 18/12 23:05 | Ghép hai yêu cầu `Range` độc lập tại byte 4.194.304 | Hai phản hồi `206`, `Content-Range: bytes 4194304-11946127/11946128`, SHA-256 khớp, chưa có `ETag`. Sau khi nhận byte cuối vẫn có 1 lượt đang giữ. Client B vào hàng chờ `202`; lần đo đầu kiểm tra tải của B thất bại, cần ghi trạng thái chi tiết trước khi kết luận. |
| 18/12 23:06 | Lặp lại phép ngắt và ghi trạng thái vé B mỗi giây | Tái hiện cùng lỗi trình duyệt. B chờ ở giây 0, 10, 20; nhận lượt và HTTP `200` sau 28,078 giây tính từ khi B xin lượt. SHA-256 khớp, hàng đợi về 0/0. Chưa xác định lý do lần đo đầu của B thất bại. |
| 18/12 23:06 | So sánh `off`/`auto` trong Chromium | 8/8 lượt khớp SHA-256 sau tải xuống. Xem bảng dưới. |
| 18/12 23:08 | Hai đợt, mỗi đợt 100 GET tuần tự trên tệp 24 MiB, `off`, `/data` trên lớp ghi Docker | Mỗi đợt: 50 ngắt sau 128 KiB, 50 tải đủ. Tổng 100/100 tệp tải đủ khớp SHA-256. Sau từng GET hàng đợi về 0/0, thời gian quan sát lâu nhất 20,84 ms. Đây là thử ngắn, mỗi GET có `User-Agent` riêng. |
| 18/12 23:09 | Hai GET cùng tệp chạy đồng thời, `MAX_DOWNLOADS=1` | Lặp lại hai lần với cùng IP và `User-Agent`: A và B đều nhận `200`, bộ đếm chỉ ghi 1. C khác `User-Agent` vào hàng chờ `202`. Đóng B, C nhận `200` khi A vẫn mở. C tải xong, số lượt về 0 dù A chưa đọc hết. A và C đều khớp SHA-256. |
| 18/12 23:09 | Đối chứng đổi `User-Agent` của B, giữ cùng IP và tệp trong lần thử | A nhận `200`, B nhận `202`, sau khi A hoàn tất B nhận `200`; cả hai khớp SHA-256. |
| 18/12 23:10 | Bộ nhớ sau 5 tệp × 24 MiB | `docker stats` báo 132,2 MiB; cgroup ghi `active_file` ~120 MiB, `anon` ~7,95 MiB; RSS tiến trình 17.560 KiB. `oom_kill=0`. Cần kiểm tra khi dữ liệu vượt giới hạn RAM. |
| 18/12 23:11 | Thêm 7 tệp × 24 MiB, tổng 288 MiB trên container giới hạn 256 MiB | 7/7 SHA-256 khớp. RSS 17.732 KiB, `anon` ~8,05 MiB, `oom_kill=0`. Một lượt upload và hoàn tất mất 1,897 giây, 6 lượt khác 0,196–0,296 giây. Tiếp tục so sánh hai hạn mức bên dưới. |
| 18/12 23:12–23:13 | Hai container mới, 256 và 512 MiB, 12 lượt × 320 MiB | 12/12 SHA-256 khớp. Cả hai cấu hình có PUT chậm ở các vị trí khác nhau. Đã dừng toàn bộ container và proxy thử nghiệm cục bộ. |

### Phân biệt ba tình huống tải xuống

1. **Đứt giữa chừng:** `web/app_download.js:259–299` hủy luồng ghi sau lỗi, không có vòng thử lại. Trong hai lần thử, hàng đợi trống khi ứng dụng báo lỗi. Proxy đã được chủ động đặt để ngắt; chưa chứng minh bên nào đã cắt hai lượt tải thực tế.
2. **Giữ lượt sau Range:** `internal/httpx/server.go:1138–1146` chỉ trả lượt ngay sau phản hồi toàn tệp không Range. `internal/queue/queue.go` đặt thời hạn giữ lượt tải xuống 30 giây kể từ hoạt động cuối. Đây là cơ chế hỗ trợ tải tiếp có thể khiến người kế tiếp phải chờ.
3. **Hai GET dùng chung lượt:** `downloadKey` ghép IP, 128 byte đầu của `User-Agent` và ID tệp (`internal/httpx/server.go:1227–1233`). `AcquireDownload` trả vé hiện có, `ReleaseDownload` xóa theo khóa, không đếm các luồng cùng khóa (`internal/queue/queue.go:308–319,376–384`). Hậu quả quan sát được là cấp lượt sớm và báo thiếu số luồng, chưa có bằng chứng trực tiếp gây đứt kết nối.

### Nén: tổng byte nội dung của ba PUT mỗi tệp

Hai container cùng image, mỗi container 256 MiB RAM, `MAX_UPLOADS=MAX_DOWNLOADS=1`, dữ liệu thử trong `tmpfs`. Mỗi hàng dùng cùng dãy byte cho hai chế độ. Không tính header hay chi phí TLS.

| Mẫu thử | `off` | `auto` | Dạng lưu khi `auto` |
|---|---:|---:|---|
| ZIP bản Windows rc.1 trong `dist` | 11.946.128 | 11.946.128 | raw |
| 9 MiB ký tự A, `text/plain` | 9.437.184 | 9.250 | gzip |
| Chính 9 MiB đó, gắn `image/jpeg` để cô lập tác động MIME | 9.437.184 | 9.437.184 | raw |
| Dữ liệu ZIP đã thay 64 KiB đầu bằng số 0, `application/octet-stream` | 11.946.128 | 11.867.377 | gzip |

Mẫu cuối tiết kiệm khoảng 0,66% dù phần đầu rất dễ nén. Quyết định hiện dựa trên mẫu đầu và MIME (`web/app.js:275–285`, `internal/httpx/server.go:413–424`). Các GET mặc định nhận đủ byte gốc, không có `Content-Encoding`. Chưa biết ZIP 2 GB ngoài mạng dùng kiểu lưu nào.

### RAM và I/O: có độ trễ cục bộ, chưa xác định nguyên nhân trên CasaOS

Mỗi nhóm dùng chung một tệp ngẫu nhiên 320 MiB cho cả hai hạn mức; nhóm Windows và nhóm Linux sinh mẫu riêng. Thứ tự mỗi nhóm: 256, 512, 512, 256, 256, 512 MiB. Mỗi lượt gồm tạo phiên, 80 PUT **tuần tự** × 4 MiB, hoàn tất rồi tải về kiểm SHA-256. Bảng tính thời gian từ tạo phiên đến khi nhận kết quả hoàn tất, không tính tải về. `COMPRESS=off`, Docker trên WSL, dữ liệu trên lớp ghi của container, không qua Cloudflare. Trình duyệt thực dùng tối đa ba PUT song song.

| Nơi chạy client | RAM container | Ba lần upload (giây) | Trung vị | PUT chậm nhất |
|---|---:|---:|---:|---:|
| Windows → WSL | 256 MiB | 5,123 / 5,206 / 5,023 | 5,123 s | 1,999 s |
| Windows → WSL | 512 MiB | 4,983 / 4,186 / 2,982 | 4,186 s | 1,836 s |
| Trong WSL | 256 MiB | 2,150 / 5,404 / 4,503 | 4,503 s | 1,664 s |
| Trong WSL | 512 MiB | 2,241 / 2,929 / 2,316 | 2,316 s | 0,412 s |

Hai container không có sự kiện OOM. Sau mỗi bên 6 lượt, `io.pressure` (`full total`) tích lũy khoảng 5,57 giây ở 256 MiB và 1,98 giây ở 512 MiB. Đây là thời gian chờ I/O của cả nhóm tiến trình, không thể gán trực tiếp cho một PUT. Bộ nhớ đệm tệp giải thích phần lớn mức dùng RAM tăng trong thử nghiệm ngắn. Chưa đủ dữ liệu để kết luận rò rỉ bộ nhớ, khuyến nghị đổi RAM mặc định hay quy lỗi cho uptime.

### Bằng chứng còn cần từ máy chủ thật

- [ ] Lúc khỏe và lúc chậm: ghi phiên bản `/api/healthz`, thời gian chạy app và tunnel, RAM, CPU, dung lượng trống, I/O đĩa, SQLite/WAL, thời điểm dọn dẹp và `/api/queue/status`. Phân biệt bộ nhớ tiến trình với bộ nhớ đệm tệp.
- [ ] Khi lỗi giữa chừng: đối chiếu giờ có múi giờ, số byte đã nhận, trạng thái HTTP, lỗi trình duyệt, `CF-Ray` nếu có và lỗi `cloudflared` cùng thời điểm. Không đưa mã phiên hoặc liên kết riêng vào nhật ký.
- [ ] So sánh cùng tệp, cùng máy và cùng chế độ nén trước/sau mỗi thay đổi. Nếu chỉ tunnel chậm thì kiểm tra đường truyền và tunnel; nếu LAN cùng chậm thì ưu tiên đo ứng dụng và ổ đĩa. Không xóa `/data` để thử nghiệm.

**Tái kiểm tra cục bộ:** mã thử tạm trong `%LOCALAPPDATA%\Temp\opencode` gồm `rc2-cut-proxy.go`, `playwright-test-rc2-transfer.js`, `rc2-cycles.go`. Chỉ dùng với container thử dùng một lần trên loopback. Các tệp này không thuộc kho mã và có thể bị hệ điều hành dọn. Không có tác vụ theo dõi chạy nền sau vòng thử này.
