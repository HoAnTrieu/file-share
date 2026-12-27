# Task 3 report — release packaging

Implemented runtime and Docker build defaults at 2.0.0, updated Compose image references, exposed optional `MAX_STORAGE_BYTES` in `.env.example` and Compose variants, and configured `release.sh` to default to `hoantrieu/file-transfer-exe:2.0.0` without tagging or publishing `latest`. Explicit `PUSH=1` still publishes the versioned image. Expanded `.dockerignore` for benchmark and personal-data patterns.

Validation: `python -B tests/rc5_release.py --no-docker` passed static packaging checks, local build, runtime, restart, encrypted traffic/storage, legacy-volume refusal, and admin checks. Docker runtime/compose checks were skipped because no local Docker daemon was available. No publication performed.

Follow-up: removed stale release.sh guidance implying `DOCKERHUB_USER` must be exported on the homelab; the Compose default already targets `hoantrieu`.
