# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM node:24-alpine AS web-build
ARG PNPM_VERSION=12.26.0
WORKDIR /src
RUN npm install --global pnpm@${PNPM_VERSION}
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY web/package.json ./web/package.json
RUN --mount=type=cache,id=nsb-pnpm,target=/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /pnpm/store
COPY scripts/build-app.mjs scripts/check-dist.mjs ./scripts/
COPY web/ ./web/
RUN mkdir -p web/dist && touch web/dist/.keep && pnpm run build:web

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS server-build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-build /src/web/dist ./web/dist
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" \
    -o /out/sourcebucket ./cmd/sourcebucket

FROM alpine:3.23 AS runtime
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 sourcebucket \
    && adduser -S -D -H -u 10001 -G sourcebucket sourcebucket \
    && mkdir -p /app /data \
    && chown 10001:10001 /data \
    && chmod 0700 /data
WORKDIR /app
COPY --from=server-build /out/sourcebucket /usr/local/bin/sourcebucket
COPY LICENSE /usr/share/licenses/ni-sourcebucket/LICENSE
ENV NSB_HOST=0.0.0.0 \
    NSB_PORT=8480 \
    NSB_PUBLIC_URL=http://127.0.0.1:8480 \
    NSB_DATA_DIR=/data \
    NSB_DB_PATH=/data/sourcebucket.db \
    NSB_STORAGE_DIR=/data/blobs
USER 10001:10001
VOLUME ["/data"]
EXPOSE 8480
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8480/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/sourcebucket"]
