# rc.5.2 public HTTPS browser benchmark

Single Chromium E2EE upload/download through `https://transferexe.mrhattheit.org/`. Uses a deterministic, non-sensitive 8 MiB fixture and validates downloaded SHA-256. Internet/tunnel timings are not a local-engine comparison. The upload creates one transfer record, retained until normal expiry (admin deletion is disabled).

| UTC | Payload | Upload | Upload Mbps | Download | Download Mbps | SHA-256 |
|---|---:|---:|---:|---:|---:|---|
| 2026-12-21T20:18:55.226098+00:00 | 8 MiB | 5.536 s | 12.121 | 1.370 s | 49.0 | 72209a3ff05e2dd82d860e8de0cfe0465bf499924d528f40581400b62b1b9089 |
