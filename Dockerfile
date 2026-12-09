# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/transfer . \
    && mkdir -p /out/data

# scratch: no shell, no package manager, no curl. The binary itself is the
# healthcheck (`transfer -healthcheck`), so this works without extra tools.
FROM scratch
ARG VERSION=dev
LABEL org.opencontainers.image.title="TRANSFER.EXE" \
      org.opencontainers.image.description="Single-file, no-sign-in file transfer" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/transfer /transfer
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
ENV DATA_DIR=/data
EXPOSE 18080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/transfer", "-healthcheck"]
ENTRYPOINT ["/transfer"]
CMD ["--data", "/data", "--listen", "0.0.0.0:18080"]
