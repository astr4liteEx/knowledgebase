# syntax=docker/dockerfile:1.7
# knowledgebase and knowledgebase-server. WITH_CHECKS=1 (the default) bundles the pinned prosecheck and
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
    ldflags="-s -w -buildid= -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$VERSION"; \
    go build -trimpath -ldflags "$ldflags" -o /out/knowledgebase ./cmd/knowledgebase; \
    go build -trimpath -ldflags "$ldflags" -o /out/knowledgebase-server ./cmd/knowledgebase-server

FROM debian:bookworm-slim AS checks
ARG WITH_CHECKS=1
ARG TARGETARCH
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY versions /tmp/versions
RUN set -eu; \
    arch=${TARGETARCH:-amd64}; \
    mkdir -p /opt/prosecheck/backends; \
    if [ "$WITH_CHECKS" = "1" ]; then \
        line=$(awk -v a="linux/$arch" '$1 == "prosecheck_asset" && $2 == a' /tmp/versions); \
        [ -n "$line" ] || { echo "versions: no prosecheck asset for linux/$arch" >&2; exit 1; }; \
        url=$(printf '%s\n' "$line" | awk '{print $3}'); \
        sha=$(printf '%s\n' "$line" | awk '{print $4}'); \
        curl -fsSL -o /tmp/prosecheck.tgz "$url"; \
        echo "$sha  /tmp/prosecheck.tgz" | sha256sum -c -; \
        tar -xzf /tmp/prosecheck.tgz -C /opt/prosecheck --strip-components=1; \
        install -m 0755 /opt/prosecheck/prosecheck /usr/local/bin/prosecheck; \
        HOME=/tmp XDG_DATA_HOME=/opt/prosecheck/data PROSECHECK_BACKENDS=/opt/prosecheck/backends prosecheck setup; \
        for exe in /opt/prosecheck/data/prosecheck/backends/*/*; do \
            [ -x "$exe" ] || continue; \
            install -m 0755 "$exe" "/opt/prosecheck/backends/$(basename "$exe")"; \
        done; \
        rm -rf /opt/prosecheck/data /tmp/prosecheck.tgz; \
    else \
        echo "knowledgebase: building the slim image; policy checks will be disabled"; \
    fi; \
    chmod -R a+rX /opt/prosecheck

FROM debian:bookworm-slim AS runtime
ARG VERSION=0.0.0-dev
LABEL org.opencontainers.image.title="knowledgebase" \
      org.opencontainers.image.description="A typed, reviewable knowledge base server and client" \
      org.opencontainers.image.source="https://github.com/astr4liteEx/knowledgebase" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}"
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 knowledgebase \
    && useradd --uid 10001 --gid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin knowledgebase
WORKDIR /app
COPY --from=build /out/knowledgebase /usr/local/bin/knowledgebase
COPY --from=build /out/knowledgebase-server /usr/local/bin/knowledgebase-server
COPY --from=checks /opt/prosecheck /opt/prosecheck
COPY schema /app/schema
COPY seed /app/seed
COPY docker/entrypoint.sh /usr/local/bin/knowledgebase-entrypoint
ENV HOME=/data \
    KNOWLEDGEBASE_DATA_DIR=/data \
    PROSECHECK_BACKENDS=/opt/prosecheck/backends
RUN chmod 0755 /usr/local/bin/knowledgebase /usr/local/bin/knowledgebase-server /usr/local/bin/knowledgebase-entrypoint \
    && if [ -x /opt/prosecheck/prosecheck ]; then ln -s /opt/prosecheck/prosecheck /usr/local/bin/prosecheck; fi \
    && mkdir -p /data /backups \
    && chown 10001:10001 /data /backups
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/knowledgebase-server", "healthcheck", "--url", "http://127.0.0.1:8080/readyz"]
ENTRYPOINT ["/usr/local/bin/knowledgebase-entrypoint"]
CMD ["serve"]
