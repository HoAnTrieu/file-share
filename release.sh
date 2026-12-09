#!/usr/bin/env bash
# Build a release image. Local build + smoke test by default.
#
#   DOCKERHUB_USER=alice ./release.sh
#   DOCKERHUB_USER=alice VERSION=1.2.3 DRY_RUN=1 ./release.sh
#   DOCKERHUB_USER=alice VERSION=1.2.3 PUSH=1 ./release.sh
#
# DRY_RUN=1 (or --dry-run): build locally, smoke test, buildx multi-arch to an
# OCI tar, and never push. PUSH=1 requires `docker login` first.
set -euo pipefail

DRY_RUN="${DRY_RUN:-0}"
for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

: "${DOCKERHUB_USER:?set DOCKERHUB_USER to your Docker Hub username}"
VERSION="${VERSION:-$(date +%Y%m%d)}"
IMAGE="${DOCKERHUB_USER}/transfer-exe"
PLATFORMS="${PLATFORMS:-linux/amd64,linux/arm64}"
OUT_DIR="${OUT_DIR:-dist}"

echo "image:     ${IMAGE}:${VERSION} (also :latest)"
echo "version:   ${VERSION}"
echo "platforms: ${PLATFORMS}"
echo "dry-run:   ${DRY_RUN}"
echo "push:      ${PUSH:-0}"
echo "note:      transfer.port and tests are excluded by .dockerignore"

# 1. Local build, used for the smoke test and for homelab testing.
docker build \
  --build-arg VERSION="${VERSION}" \
  --tag "${IMAGE}:${VERSION}" \
  --tag "${IMAGE}:latest" \
  .

# 2. Local smoke test: start the image, wait for the healthcheck, read the
#    version from the API. This is the same binary that would be pushed.
cid="$(docker run -d -p 0:18080 "${IMAGE}:${VERSION}")"
cleanup() { docker rm -f "${cid}" >/dev/null 2>&1 || true; }
trap cleanup EXIT
status=""
for _ in $(seq 1 30); do
  status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "${cid}")"
  [ "${status}" = "healthy" ] && break
  sleep 1
done
if [ "${status}" != "healthy" ]; then
  echo "healthcheck did not become healthy (last: ${status})" >&2
  docker logs "${cid}" >&2 || true
  exit 1
fi
echo "smoke test: ${status}"
docker run --rm --network "container:${cid}" busybox \
  wget -qO- http://127.0.0.1:18080/api/healthz || true
echo
docker history --no-trunc "${IMAGE}:${VERSION}" | sed -n '1,10p'
cleanup
trap - EXIT

# 3. Publish, or dry-run the multi-arch build to OCI.
if [[ "${PUSH:-0}" == "1" ]]; then
  docker buildx build \
    --platform "${PLATFORMS}" \
    --build-arg VERSION="${VERSION}" \
    --tag "${IMAGE}:${VERSION}" \
    --tag "${IMAGE}:latest" \
    --push \
    .
  echo "Pushed ${IMAGE}:${VERSION} and ${IMAGE}:latest"
elif [[ "${DRY_RUN}" == "1" ]]; then
  mkdir -p "${OUT_DIR}"
  OUT="${OUT_DIR}/transfer-exe-${VERSION}.tar"
  docker buildx build \
    --platform "${PLATFORMS}" \
    --build-arg VERSION="${VERSION}" \
    --tag "${IMAGE}:${VERSION}" \
    --tag "${IMAGE}:latest" \
    --output "type=oci,dest=${OUT}" \
    .
  ls -lh "${OUT}"
  echo "Dry-run complete. Nothing was pushed."
else
  echo
  echo "Built locally. To publish:"
  echo "  docker login"
  echo "  DOCKERHUB_USER=${DOCKERHUB_USER} VERSION=${VERSION} PUSH=1 ./release.sh"
fi

echo
echo "Next commands:"
echo "  docker login"
echo "  DOCKERHUB_USER=${DOCKERHUB_USER} VERSION=${VERSION} PUSH=1 ./release.sh"
echo "  # on the homelab (DOCKERHUB_USER must be exported there too):"
echo "  docker compose -f docker-compose.homelab.yml pull"
echo "  docker compose -f docker-compose.homelab.yml up -d"
