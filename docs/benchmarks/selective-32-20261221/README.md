# Giai đoạn 2 — 32 vùng lấy mẫu và Web Worker

21/12/2026 · Windows · Chromium 156.0.8078.4 · rc.4.0 tại `c8f1fb8` · 127.0.0.1.

**200/200 lượt khớp SHA-256 sau GET qua API.** Không có retry. Mỗi tệp có cùng hash qua 25 lượt. Mỗi lượt tổng byte body PUT bằng số byte lưu. [CSV gốc](runs.csv) · [Mốc 3 vùng](../selective-20261221/README.md).

## Thời gian trung vị từ click tới khi hiện link (ms)

| Tệp | RAW | AUTO rc.4.0 | 3 vùng | 32 vùng | 32 vùng + Worker |
|---|---:|---:|---:|---:|---:|
| ZIP bản build | 1628,1 | 2105,8 | 1641,8 | 1632,0 | 1654,2 |
| RAR bản build | 1516,9 | 1919,0 | 1472,0 | 1520,1 | 1521,5 |
| Log lặp | 559,6 | 283,3 | 286,1 | 288,7 | 247,8 |
| Hỗn hợp theo part | 881,4 | 864,7 | 680,0 | 711,0 | 721,7 |
| Hỗn hợp trong part (`marginal`) | 1159,9 | 1481,8 | 1355,8 | 1490,7 | 1278,4 |
| Log bị mẫu 3 vùng bỏ sót | 367,5 | 172,3 | 370,5 | 173,3 | 189,6 |
| Nhiễu xen log tại 3 vùng | 597,6 | 729,3 | 715,1 | 621,8 | 609,7 |
| Log bị mẫu 32 vùng bỏ sót | 380,0 | 174,0 | 185,5 | 368,5 | 400,2 |

## Kết luận

- So với AUTO, 32 vùng giảm thời gian ZIP 22,5% và RAR 20,8%, nhanh hơn ở cả 5 vòng mỗi loại. ZIP: 1606,2–1814,1 ms so với 2079,6–2465,9 ms; RAR: 1479,4–1555,5 so với 1901,3–1925,9 ms. Thời gian tới PUT đầu giảm từ 435,8 xuống 95,7 ms và từ 425,7 xuống 100,5 ms. ZIP gửi thêm 8.777 byte; RAR giữ nguyên. Phần lớn lợi ích đã có ở 3 vùng.
- Worker cho cùng quyết định và số byte với 32 vùng ở cả tám loại. Thời gian trung vị giảm 14,2% với log và 14,2% với `marginal` so với 32 vùng trên luồng chính, nhanh hơn cả 5 vòng mỗi loại. ZIP và RAR tăng 1,36% và 0,09%, khoảng đo chồng lấn. Trung vị khoảng cách khung hình lớn nhất giảm từ 549,8 xuống 333,3 ms cho ZIP và từ 524,8 xuống 299,9 ms cho RAR. Vẫn có khoảng ngắt dài; phép đo này chưa xác định nguyên nhân hoặc độ trễ thao tác của người dùng.
- 32 vùng đưa `hidden-log` từ 4.194.304 về 77.813 byte như AUTO. Với `hidden-noise`, gửi thêm 63.658 byte so với AUTO. Với `trap32` cố ý đặt nhiễu vào đúng vị trí mới, cả hai cách chạy 32 vùng gửi 4.194.304 thay vì 81.646 byte (51,4 lần). Đây là sai lệch quyết định nén; nội dung khôi phục chính xác. Các ca dựng sẵn không cho biết tần suất ngoài thực tế.
- **Giữ AUTO hiện tại.** Bước thử tiếp theo: thay đổi vị trí trong từng vùng theo từng part, ghi seed để tái lập và so với AUTO trên nhiều tệp, nhiều seed. Cách này vẫn có thể bỏ sót dữ liệu. Đo đối chứng trên đường truyền thực trước khi chọn mặc định. Tách E2EE khỏi quyết định nén.

## Phương pháp và giới hạn

Dùng bản thử tạm ngoài ứng dụng, dựa trên `tests/bench_selective.py` và `tests/probe_compression.js`. Tạo ZIP Deflate và RAR 7.23 `-m3` từ cùng `transfer.exe` do `go build` tạo, lần lượt 18.587.768 và 16.697.511 byte. Năm mẫu tổng hợp đầu dùng `cases()` của giai đoạn 1. `trap32` là một part log 4 MiB thay 32 cửa sổ mẫu bằng dữ liệu ngẫu nhiên cùng vị trí. Không đo tệp người dùng, máy cách 50 km, Tunnel, tải Range/resume, E2EE hay tệp 10 GiB.

Mỗi vòng xáo thứ tự tệp với Python `Random(20261221 + i)`, i từ 0 tới 4, xoay danh sách `raw,auto,p5,s5,w5` sang trái i vị trí. Mỗi nhóm năm chế độ dùng server và kho tạm riêng; mỗi lượt mở trang mới. Part 4 MiB, tối đa 3 PUT. Ba cách lấy mẫu dùng ngưỡng tiết kiệm 5% trên 64 KiB, giữ GZIP toàn part nếu nhỏ hơn RAW. Part ≤64 KiB dùng AUTO trực tiếp. `p5` dùng mẫu 16/32/16 KiB. `s5` chia n byte thành 32 vùng có biên `a=floor(i*n/32)`, `b=floor((i+1)*n/32)`; lấy 2048 byte từ `a+floor((b-a-2048)*((19*i+11) mod 32)/32)` với i từ 0 đến 31. `w5` chuyển quyền sở hữu buffer sang tối đa ba Worker tạo theo nhu cầu và dùng lại trong lượt; thời gian bao gồm khởi tạo.

`max_frame_gap` lấy từ `requestAnimationFrame` trong khi tải lên, có thể chứa một phần khung kết thúc. `probe_ms`, `gzip_ms`, `put_ms` cộng các hoạt động có thể chồng lấn. `renderer_task_ms` và `heap_end` không đại diện cho toàn bộ CPU hoặc RAM của Worker. Đọc `ms` để so thời gian thực giữa các chế độ trên cùng tệp. Đây là báo cáo thử nghiệm; bộ chạy giai đoạn 1 trong repo chưa có `s5` và `w5`.
