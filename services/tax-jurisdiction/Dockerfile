# ─── Stage 1: Builder ────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS builder

RUN apk add --no-cache git ca-certificates

WORKDIR /build

COPY packages/platform/ packages/platform/
COPY services/tax-jurisdiction/go.mod services/tax-jurisdiction/go.sum services/tax-jurisdiction/
WORKDIR /build/services/tax-jurisdiction
RUN go mod download && go mod verify

COPY services/tax-jurisdiction/ .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build \
      -ldflags="-w -s -extldflags '-static'" \
      -o /out/server \
      ./cmd/server

# ─── Stage 2: Runtime ─────────────────────────────────────────────────────────
FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app

COPY --from=builder /out/server ./server
COPY services/tax-jurisdiction/migrations/ ./migrations/

RUN chown -R appuser:appgroup /app

USER appuser

# HTTP REST Gateway | gRPC
EXPOSE 8089 50065

HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://localhost:8089/health || exit 1

ENTRYPOINT ["./server"]
