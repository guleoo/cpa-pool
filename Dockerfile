# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM node:20-bookworm-slim AS frontend-build

WORKDIR /app/frontend

COPY frontend/package.json frontend/package-lock.json ./
RUN --mount=type=cache,id=cpa-pool-npm,target=/root/.npm,sharing=locked \
    npm ci --prefer-offline

COPY VERSION ../VERSION
COPY frontend/ ./
RUN npm run build


FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS backend-build

ARG TARGETOS
ARG TARGETARCH
ARG APP_VERSION
ARG APP_REPO

WORKDIR /app/backend

COPY VERSION /app/VERSION
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,id=cpa-pool-gomod,target=/go/pkg/mod,sharing=locked \
    go mod download

COPY backend/ ./
RUN --mount=type=cache,id=cpa-pool-gomod,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,id=cpa-pool-gobuild,target=/root/.cache/go-build,sharing=locked \
    : "${TARGETOS:?TARGETOS is required}" && \
    : "${TARGETARCH:?TARGETARCH is required}" && \
    ver="${APP_VERSION:-$(tr -d '[:space:]' < /app/VERSION)}" && \
    ver="${ver#v}" && \
    ldflags="-s -w" && \
    if [ -n "$ver" ]; then ldflags="$ldflags -X cpa-pool/backend/internal/cpamanager.CurrentPoolVersion=$ver"; fi && \
    if [ -n "$APP_REPO" ]; then ldflags="$ldflags -X cpa-pool/backend/internal/cpamanager.DefaultPoolRepo=$APP_REPO"; fi && \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags="$ldflags" -o /out/cpa-pool ./cmd/cpa-pool


FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS runtime-assets

RUN --mount=type=cache,id=cpa-pool-apt-cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,id=cpa-pool-apt-lists,target=/var/lib/apt/lists,sharing=locked \
    apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        ca-certificates \
        tzdata


FROM debian:bookworm-slim AS runtime

ENV CPA_POOL_DATA_DIR=/app/data \
    CPA_POOL_FRONTEND_DIST=/app/frontend/dist

WORKDIR /app

COPY --from=backend-build /out/cpa-pool /app/cpa-pool
COPY --from=frontend-build /app/frontend/dist /app/frontend/dist
COPY --from=runtime-assets /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=runtime-assets /usr/share/zoneinfo /usr/share/zoneinfo

EXPOSE 18317

CMD ["/app/cpa-pool"]
