# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=2.0.0-rc.5.3
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/transfer . \
    && mkdir -p /out/data

# One non-root runtime with a shell for the CasaOS Terminal.
FROM busybox:stable@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662
ARG VERSION=2.0.0-rc.5.3
LABEL org.opencontainers.image.title="TRANSFER.EXE" \
      org.opencontainers.image.description="End-to-end encrypted single-file, no-sign-in file transfer (e2ee-v1)" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/transfer /transfer
COPY --from=build --chown=65532:65532 /out/data /data
RUN mkdir -p /usr/local/bin \
    && printf '%s\n' '#!/bin/sh' 'exec /transfer --dashboard-once "$@"' > /usr/local/bin/status \
    && printf '%s\n' '#!/bin/sh' 'exec /transfer --dashboard "$@"' > /usr/local/bin/dashboard \
    && chmod 755 /usr/local/bin/status /usr/local/bin/dashboard
USER 65532:65532
ENV DATA_DIR=/data
EXPOSE 18080
# Optional LAN HTTPS. Publish only on the host's private IP.
EXPOSE 18443
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/transfer", "-healthcheck"]
ENTRYPOINT ["/transfer"]
CMD ["--data", "/data", "--listen", "0.0.0.0:18080"]
