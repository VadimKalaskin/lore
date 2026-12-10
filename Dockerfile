# syntax=docker/dockerfile:1

# lore daemon image: MCP + REST + embedded UI. PostgreSQL (pgvector) runs in
# its own container, see deploy/compose.all-in-one.yml and docs/docker.md.

# --- UI (built once on the build platform; the output is arch-independent)
FROM --platform=$BUILDPLATFORM node:20-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# --- binary (cross-compiled on the build platform, no cgo)
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/lore ./cmd/lore

# --- runtime: alpine rather than distroless because git ingestion shells out
# to git, and the healthcheck needs wget.
FROM alpine:3.22
RUN apk add --no-cache ca-certificates git tzdata \
    && adduser -D -H -u 10001 -h /home/lore lore \
    && mkdir -p /home/lore && chown lore:lore /home/lore
COPY --from=go /out/lore /usr/local/bin/lore
USER 10001:10001
ENV HOME=/home/lore \
    LORE_LISTEN=0.0.0.0:7777 \
    LORE_LISTEN_ALLOW_ANY=1 \
    LORE_LOG_DIR=-
# Publish this port on the host's loopback only (-p 127.0.0.1:7777:7777):
# the daemon has no authentication. See docs/adr/0007-container-listen.md.
EXPOSE 7777
HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:7777/api/v1/health || exit 1
ENTRYPOINT ["lore"]
CMD ["serve"]
