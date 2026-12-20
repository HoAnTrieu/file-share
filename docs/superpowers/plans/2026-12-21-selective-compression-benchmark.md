# Selective Compression Benchmark Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Đo thời gian đến khi có link và chi phí nén theo part trên Chromium cục bộ.

**Architecture:** Playwright thay hàm nén trong trang thử, giữ giao thức rc.4.0. Python chạy máy chủ tạm, đối chiếu kết quả và tạo CSV.

**Tech Stack:** Go, Python, Playwright Chromium, CompressionStream.

**Spec:** [Thiết kế đã duyệt](../specs/2026-12-21-selective-compression-benchmark-design.md)

## Global Constraints

Chỉ 127.0.0.1, `COMPRESS=auto`, kho tạm, không đổi sản phẩm hoặc dịch vụ.
Part 4 MiB, tối đa 3 PUT đồng thời, giữ retry, xác minh SHA-256 từng lượt.
RAW, AUTO, mẫu 1/5/10%, 5 lượt mỗi tổ hợp, đảo thứ tự.

## Review Focus

- Đuôi 65536 byte chỉ nén một lần.
- Mẫu dễ nén có thể dẫn đến nén toàn phần vô ích.
- Mẫu khó nén có thể bỏ sót phần lớn log.
- Retry làm tăng byte gửi dù dung lượng đã lưu không đổi.
- GET sai dữ liệu hoặc timeout phải hiện trong báo cáo.

### Task 1: Đo quyết định từng part

**Files:** tạo `tests/probe_compression.js`, `tests/test_probe_compression.py`.

**Interfaces:** `window.installProbe(mode)` nhận `raw|auto|p1|p5|p10`, bọc `encodePart`, `gzipPart`, `sendPart` và xuất `window.metrics` gồm các lần lấy mẫu, nén toàn phần, PUT (ms và byte). Giữ kiểu trả về của từng hàm.

- [ ] Viết test Chromium `test_boundary` khẳng định `full == 1 and probes == 0` tại 65536; `test_misleading_samples` kiểm tra cả hai chiều với phần giữa ngoài mẫu đảo tính dễ nén, `test_retry` gọi gửi hai lần với cùng body 100 byte và kiểm tra `put_bytes == 200`.
- [ ] `python tests/test_probe_compression.py` phải báo thiếu script.
- [ ] Cài bộ đo bằng `performance.now()`; giữ AUTO gốc, RAW bỏ qua gzip. Trên 65536 byte ghép mẫu 16384/32768/16384 byte đầu/giữa/cuối, gọi GZIP gốc, nén toàn phần bằng AUTO nếu `100 * compressed <= (100 - threshold) * 65536`. Ghi riêng từng lần, tránh cộng thời gian chồng lấn vào thời gian toàn lượt.
- [ ] Chạy lại test, yêu cầu tất cả đạt.
- [ ] `git add -- tests/probe_compression.js tests/test_probe_compression.py` rồi commit theo hai đường dẫn với tiêu đề `test: measure browser compression decisions`.

### Task 2: Đo và đối chiếu

**Files:** tạo `tests/bench_selective.py`, `tests/test_bench_selective.py`, `docs/benchmarks/selective-20261221/{runs.csv,README.md}`.

**Interfaces:** `cases() -> dict[str, bytes]`, `validate(expected: bytes, received: bytes) -> None`, `summarize(rows: list[dict]) -> str`; dùng `installProbe` từ Task 1.

- [ ] Viết `test_cases` kiểm tra `cases() == cases()`; `test_corruption` yêu cầu `validate(b'a', b'b')` ném `ValueError`; `test_timeout` yêu cầu `summarize` báo 1 lỗi khi chỉ có một lượt timeout.
- [ ] `python tests/test_bench_selective.py` phải báo thiếu module.
- [ ] Tạo dữ liệu seed cố định, ZIP cố định timestamp, log, ngẫu nhiên, hỗn hợp giữa các part và trong part, hai mẫu đánh lừa, đuôi ngắn. Chỉ thêm tệp thật được phép. Build `go build -o <temp>/transfer.exe .`, chạy `-listen 127.0.0.1:<port> -data <temp>/data -base-url http://127.0.0.1:<port>`, dọn tiến trình và thư mục khi kết thúc kể cả lỗi.
- [ ] Theo `tests/compression_browser_e2e.py`, dùng trang mới từng lượt, xoay thứ tự 5 chế độ. Đo từ click tới `#shareCard`, Complete riêng, ghi số liệu Task 1, phiên bản, hash và lỗi; đối chiếu `compressionStats` và GET. Ghi CPU/RAM nếu đo được, ghi rõ giới hạn. Không lưu link hoặc token.
- [ ] `python tests/test_bench_selective.py` phải đạt. Chạy `python tests/bench_selective.py`, kiểm tra CSV có 25 lượt mỗi loại, phân biệt lỗi với lượt thành công. Tổng hợp trung vị, min–max, byte, sai lệch mẫu so với AUTO và giới hạn suy luận.
- [ ] Commit theo bốn đường dẫn Task 2 với tiêu đề `test: benchmark selective gzip on loopback`.
