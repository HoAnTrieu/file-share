# Chromium — nén chọn lọc trên loopback

Đạt SHA-256 và kiểm tra số liệu: 175/175. Lỗi: 0.

## Kết luận ngày 21/12/2026

**Giữ AUTO hiện tại trong sản phẩm.** Trên ZIP tổng hợp, p5 giảm trung vị thời gian đến link 18,0% và thời gian tới lần gọi PUT đầu từ 426,8 xuống 97,0 ms. Cả ba part 4 MiB tránh được nén toàn phần; phần đuôi nhỏ vẫn thử nén. Dữ liệu ngẫu nhiên giảm 21,7% và hỗn hợp theo part giảm 19,4% thời gian đến link. Log lặp lại vẫn gửi 30.699 byte; khoảng thời gian đo chồng lấn với AUTO. Cả ba ngưỡng cho kết quả ZIP gần nhau, chưa có căn cứ chọn ngưỡng thắng chung.

`marginal` có ba part, mỗi cửa sổ 16 KiB chứa lần lượt 512, 1.280 hoặc 2.048 byte log rồi tới dữ liệu ngẫu nhiên. So với AUTO, p5 gửi thêm 118.618 byte, p10 thêm 432.859 byte. p1 giữ nguyên số byte nhưng trung vị thời gian cao hơn. Lợi ích phụ thuộc tốc độ đường truyền.

`hidden-log` là ca cố ý đặt dữ liệu ngẫu nhiên đúng ba vùng lấy mẫu giữa một khối log 4 MiB. Mọi ngưỡng đều bỏ qua nén, gửi 4.194.304 thay vì 77.813 byte (~54 lần). `hidden-noise` đảo bố trí: vẫn nén cả khối dù chỉ giảm khoảng 1,5%. Các ca này chỉ ra giới hạn của vị trí mẫu cố định, không ước lượng tần suất gặp ngoài thực tế. Nên thử phân tán cùng 64 KiB qua nhiều vùng và bổ sung tệp thật trước khi đổi mặc định.

## Cách đo và giới hạn

Windows, Chromium 156.0.8078.4 có cửa sổ, Go rc.4.0 trên 127.0.0.1. Chạy `python tests/bench_selective.py` từ gốc repo với Playwright và Chromium đã cài; kết quả mới ở `docs/benchmarks/selective-local/`. Dùng kho và tiến trình tạm mới mỗi nhóm năm chế độ để tránh giới hạn tạo upload. Xoay vị trí các chế độ qua năm vòng để phân bổ ảnh hưởng khởi động. Các tệp đều tổng hợp, ZIP dùng Deflate trên 12 MiB ngẫu nhiên; mixed gồm một part ngẫu nhiên, hai part log và đuôi ba byte. Không dùng ZIP/RAR của người dùng, mạng 50 km hay E2EE.

`raw` bỏ nén tại client; `auto` dùng rc.4.0. p1/p5/p10 yêu cầu mẫu GZIP 64 KiB (16 đầu, 32 giữa, 16 cuối) tiết kiệm ít nhất 1/5/10% trước khi chạy AUTO trên cả part. Tất cả dùng server AUTO. [CSV](runs.csv) ghi `ms` từ click tới khi trang đặt thẻ chia sẻ ở trạng thái hiện, trước GET xác minh; `complete_ms` dùng Resource Timing. `events` ghi ms tương đối từ lúc mở trang và thời lượng từng thao tác. Các tổng `probe_ms`, `gzip_ms`, `put_ms` có thể chồng lấn giữa ba tác vụ, bao gồm chờ lập lịch. `renderer_task_ms` và `heap_end` từ CDP đo thời lượng tác vụ renderer và heap JS tại lần đọc sau upload; chưa đo tổng CPU và RAM đỉnh toàn trình duyệt. `put_bytes` tính body yêu cầu kể cả gửi lại, chưa tính header. Không có retry; mỗi lượt tổng body bằng số byte lưu. Mỗi loại tệp có cùng SHA-256 qua 25 lượt.

Trung vị tính bằng ms; khoảng trong ngoặc là min–max. `g` = GZIP, `r` = RAW theo thứ tự part.

|Tệp|Chế độ|Lượt đạt|Click → link|PUT đầu|Số lần nén đủ|Byte lưu|Part|
|---|---|---:|---:|---:|---:|---:|---|
|zip|raw|5|1289.6 (1242.1–1480.0)|77.5|0|12586873|rrrr|
|zip|auto|5|1593.9 (1544.7–1637.6)|426.8|4|12586873|rrrr|
|zip|p1|5|1285.0 (1221.3–1316.0)|103.5|1|12586873|rrrr|
|zip|p5|5|1307.0 (1248.5–1325.3)|97.0|1|12586873|rrrr|
|zip|p10|5|1305.7 (1274.9–1313.1)|97.5|1|12586873|rrrr|
|random|raw|5|1173.7 (1166.1–1327.5)|81.7|0|12582912|rrr|
|random|auto|5|1515.7 (1472.5–1671.6)|424.5|3|12582912|rrr|
|random|p1|5|1185.4 (1163.5–1255.3)|95.9|0|12582912|rrr|
|random|p5|5|1187.1 (1144.5–1236.5)|95.4|0|12582912|rrr|
|random|p10|5|1174.0 (1148.6–1253.6)|89.9|0|12582912|rrr|
|log|raw|5|553.8 (541.5–637.5)|72.7|0|12582912|rrr|
|log|auto|5|291.5 (271.8–341.5)|189.7|3|30699|ggg|
|log|p1|5|300.0 (272.5–317.3)|200.7|3|30699|ggg|
|log|p5|5|293.2 (284.6–339.1)|189.6|3|30699|ggg|
|log|p10|5|298.2 (281.1–302.6)|199.2|3|30699|ggg|
|mixed|raw|5|915.5 (873.1–936.0)|77.0|0|12582915|rrrr|
|mixed|auto|5|865.5 (844.1–963.9)|269.7|4|4214773|rggr|
|mixed|p1|5|689.1 (669.8–778.7)|103.9|3|4214773|rggr|
|mixed|p5|5|697.5 (676.7–704.1)|96.8|3|4214773|rggr|
|mixed|p10|5|697.5 (680.1–835.0)|100.0|3|4214773|rggr|
|marginal|raw|5|1131.2 (1104.5–1163.1)|73.8|0|12582912|rrr|
|marginal|auto|5|1460.0 (1459.6–1536.8)|449.9|3|11639996|ggg|
|marginal|p1|5|1499.1 (1462.1–1537.1)|462.9|3|11639996|ggg|
|marginal|p5|5|1364.6 (1345.4–1377.1)|102.8|2|11758614|rgg|
|marginal|p10|5|1227.2 (1219.1–1248.1)|96.8|1|12072855|rrg|
|hidden-log|raw|5|376.9 (360.2–390.7)|66.3|0|4194304|r|
|hidden-log|auto|5|171.2 (162.3–176.9)|114.0|1|77813|g|
|hidden-log|p1|5|387.8 (363.6–417.5)|89.5|0|4194304|r|
|hidden-log|p5|5|377.2 (354.7–402.7)|78.9|0|4194304|r|
|hidden-log|p10|5|384.5 (368.5–459.8)|86.3|0|4194304|r|
|hidden-noise|raw|5|632.5 (590.4–805.3)|79.2|0|4194304|r|
|hidden-noise|auto|5|723.9 (720.0–771.9)|198.9|1|4130646|g|
|hidden-noise|p1|5|750.2 (721.9–839.6)|222.8|1|4130646|g|
|hidden-noise|p5|5|718.4 (704.7–968.5)|206.6|1|4130646|g|
|hidden-noise|p10|5|733.9 (706.6–972.4)|204.2|1|4130646|g|
