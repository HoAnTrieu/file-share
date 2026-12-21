# CasaOS Terminal Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Mở được Terminal CasaOS trong một image BusyBox mặc định.

**Architecture:** Giữ Go builder và thay runtime scratch bằng BusyBox chính thức. Hai script trong PATH gọi trực tiếp `/transfer`.

**Tech Stack:** Docker BuildKit, BusyBox, Go 1.24, Linux/amd64.

**Spec:** [Thiết kế A](../specs/2026-12-20-casaos-terminal-design.md)

## Global Constraints

Giữ UID/GID 65532:65532, rootfs read-only, no-new-privileges, volume `/data`, cổng 18080, 256 MiB, entrypoint và healthcheck. Không đổi COMPRESS hoặc tag đã phát hành.

## Review Focus

1. `/bin/sh` hoạt động khi khởi chạy qua exec, không thay PID 1.
2. UID/GID non-root không ghi được rootfs, ghi được volume thử.
3. `status` hoạt động không cần TTY.
4. `dashboard` hiển thị trong TTY, thoát không dừng server.
5. Healthcheck và dữ liệu vẫn hoạt động sau khởi động lại.

### Task 1: Runtime và tài liệu

**Files:** `Dockerfile`, `tests/casaos_terminal.sh`, `README.md`, `DEPLOY.md`, `progress.md`.

**Interfaces:** `status` → `/transfer --dashboard-once`; `dashboard` → `/transfer --dashboard`.

- [ ] Thêm script `tests/casaos_terminal.sh IMAGE` chạy container riêng với volume tạm, `--read-only --security-opt=no-new-privileges --memory 256m`; dọn bằng trap. Kiểm tra `docker exec "$cid" /bin/sh -c 'test "$(id -u):$(id -g)" = 65532:65532 && touch /data/check && ! touch /check'`, `ls`, `du`, `df`, `cat` và PID 1.
- [ ] Chạy `sh tests/casaos_terminal.sh hoantrieu/file-transfer-exe:2.0.0-rc.3.2`, xác nhận thiếu `/bin/sh`.
- [ ] Thay runtime bằng BusyBox stable ghim digest, tạo hai script thực thi LF trong `/usr/local/bin` bằng Dockerfile. Cập nhật hướng dẫn về shell, quyền đọc ghi dữ liệu và volume thử riêng cho rc.4.0.
- [ ] `docker build -t transfer:casaos-test . && sh tests/casaos_terminal.sh transfer:casaos-test`: xác nhận `status` chứa `TRANSFER.EXE`, `docker exec -it` với `TERM=xterm` chạy `dashboard` rồi Ctrl+C, `/transfer -healthcheck` thành công trước và sau restart, `/data/check` còn nguyên. Ghi kết quả vào progress.md, phân biệt Docker exec và GUI CasaOS thật.
- [ ] Commit theo đường dẫn, không gộp thay đổi benchmark và Compose có sẵn.
