# Multi-stage Dockerfile for headless Linyan daemon + Web workbench.
# Run with explicit cgroup resource limits, for example:
#   docker run --memory=1g --cpus=1.0 -p 127.0.0.1:41930:41930 \
#     -v "$HOME/.linyan-server:/data" linyan-daemon:local \
#     --addr 0.0.0.0:41930 --data-dir /data --static-dir /app/web \
#     --allow-remote --pairing-code "change-this-one-time-code"

FROM node:22-alpine AS web
WORKDIR /src/desktop/frontend
COPY desktop/frontend/package.json desktop/frontend/package-lock.json ./
RUN npm ci
COPY desktop/frontend/ ./
RUN npm run build

FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/linyan-daemon ./cmd/linyan-daemon \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/linyan ./cmd/linyan

FROM alpine:3.21
RUN adduser -D -H -u 10001 linyan && mkdir -p /data /app/web && chown -R linyan:linyan /data /app
COPY --from=builder /out/linyan-daemon /usr/local/bin/linyan-daemon
COPY --from=builder /out/linyan /usr/local/bin/linyan
COPY --from=web /src/desktop/frontend/dist /app/web
USER linyan
VOLUME ["/data"]
EXPOSE 41930
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:41930/api/health || exit 1
ENTRYPOINT ["/usr/local/bin/linyan-daemon"]
CMD ["--addr", "127.0.0.1:41930", "--data-dir", "/data", "--static-dir", "/app/web"]
