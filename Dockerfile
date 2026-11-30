# syntax=docker/dockerfile:1.7
# kb and kb-server. WITH_CHECKS=1 (the default) bundles the pinned themis and
# its backends; WITH_CHECKS=0 builds the slim image, whose entrypoint disables
# policy checks and says so at startup. Pins live in ./versions.
ARG GO_IMAGE=golang:1.27-bookworm

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=0.0.0-dev
ARG TARGETOS
ARG TARGETARCH
RUN set -eu; \
    os=${TARGETOS:-linux}; arch=${TARGETARCH:-amd64}; \
    export CGO_ENABLED=0 GOOS=$os GOARCH=$arch; \
    ldflags="-s -w -buildid= -X github.com/astr4liteEx/kb/internal/version.Value=$VERSION"; \
    go build -trimpath -ldflags "$ldflags" -o /out/kb ./cmd/kb; \
    go build -trimpath -ldflags "$ldflags" -o /out/kb-server ./cmd/kb-server

FROM debian:bookworm-slim AS checks
ARG WITH_CHECKS=1
ARG TARGETARCH
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY versions /tmp/versions
RUN set -eu; \
    arch=${TARGETARCH:-amd64}; \
    mkdir -p /opt/themis/backends; \
    if [ "$WITH_CHECKS" = "1" ]; then \
        line=$(awk -v a="linux/$arch" '$1 == "themis_asset" && $2 == a' /tmp/versions); \
        [ -n "$line" ] || { echo "versions: no themis asset for linux/$arch" >&2; exit 1; }; \
        url=$(printf '%s\n' "$line" | awk '{print $3}'); \
        sha=$(printf '%s\n' "$line" | awk '{print $4}'); \
        curl -fsSL -o /tmp/themis.tgz "$url"; \
        echo "$sha  /tmp/themis.tgz" | sha256sum -c -; \
        tar -xzf /tmp/themis.tgz -C /opt/themis --strip-components=1; \
        install -m 0755 /opt/themis/themis /usr/local/bin/themis; \
        HOME=/tmp XDG_DATA_HOME=/opt/themis/data THEMIS_BACKENDS=/opt/themis/backends themis setup; \
        for exe in /opt/themis/data/themis/backends/*/*; do \
            [ -x "$exe" ] || continue; \
            install -m 0755 "$exe" "/opt/themis/backends/$(basename "$exe")"; \
        done; \
        rm -rf /opt/themis/data /tmp/themis.tgz; \
    else \
        echo "kb: building the slim image; policy checks will be disabled"; \
    fi; \
    chmod -R a+rX /opt/themis

FROM debian:bookworm-slim AS runtime
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="kb" \
      org.opencontainers.image.description="A typed, reviewable knowledge base server and client" \
      org.opencontainers.image.source="https://github.com/astr4liteEx/kb" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 kb \
    && useradd --uid 10001 --gid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin kb
WORKDIR /app
COPY --from=build /out/kb /usr/local/bin/kb
COPY --from=build /out/kb-server /usr/local/bin/kb-server
COPY --from=checks /opt/themis /opt/themis
COPY schema /app/schema
COPY seed /app/seed
COPY docker/entrypoint.sh /usr/local/bin/kb-entrypoint
ENV HOME=/data \
    KB_DATA_DIR=/data \
    THEMIS_BACKENDS=/opt/themis/backends
RUN chmod 0755 /usr/local/bin/kb /usr/local/bin/kb-server /usr/local/bin/kb-entrypoint \
    && if [ -x /opt/themis/themis ]; then ln -s /opt/themis/themis /usr/local/bin/themis; fi \
    && mkdir -p /data /backups \
    && chown 10001:10001 /data /backups
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/kb-server", "healthcheck", "--url", "http://127.0.0.1:8080/readyz"]
ENTRYPOINT ["/usr/local/bin/kb-entrypoint"]
CMD ["serve"]
