# TRANSFER.EXE 2.0.0-rc.4.0 (local candidate, unpublished)

- Use fresh development storage. No pre-rc.4 migration. Old volumes and release tags are separate.
- Per-part client gzip on every file type: `auto` (default), `off`, `force`. FORCE can expand data and requires browser compression support.
- Mixed RAW/GZIP resume, original-byte SHA-256 and Range, committed savings in the browser and Linux dashboard.
- Non-root BusyBox shell with `status` and `dashboard`. No Cloudflared changes or claims of improved Tunnel throughput.

# TRANSFER.EXE v2.0.0-rc.1 (prerelease)

This prerelease is built from the reviewed working tree after the v1.0.0 release. It includes a Windows x64 GUI archive and a separately published Linux/amd64 Docker image:

`docker.io/hoantrieu/file-transfer-exe:2.0.0-rc.1`

The Docker image does **not** include arm64 support yet. The older v1.0.0 release, tag, and assets are unchanged.

Highlights:
- Optional `COMPRESS=auto` for compressible uploads (default `off`); existing raw uploads remain readable. Ordinary downloads and ranges return original bytes.
- Upload integrity, queue, range, rate-limit, and download error-handling fixes; absolute five-minute part-upload read deadline.
- Read-only Linux CLI status dashboard: `docker exec -it transfer /transfer --dashboard`.
- CasaOS Compose example and deployment/backup instructions in `DEPLOY.md`.
- Keyboard, reduced-motion, mobile and progress-feedback improvements to the web interface.

Before enabling compression or upgrading persistent data, stop the app and back up its entire `/data` volume (database **and** blobs). The v1.0.0 binary cannot correctly serve gzip uploads created by this release. A rollback must use a pre-compression backup or wait until compressed uploads have expired. Keep `TRUST_PROXY=0` unless the origin is accessible only through your trusted proxy; set `PUBLIC_URL` to the real external HTTPS hostname, not localhost.

Windows: unzip the `TRANSFER-EXE-2.0.0-rc.1-win64.zip` archive and read `README.txt`; install scripts may require elevation. The archive includes its executable SHA-256 in `SHA256SUMS.txt`. This is an unsigned prerelease; verify the archive checksum shown on the GitHub release page before installing.

Known limits: Linux image is amd64 only; no real CasaOS-host load benchmark is included. Test large transfers through your proxy/tunnel before relying on this prerelease for important data.
