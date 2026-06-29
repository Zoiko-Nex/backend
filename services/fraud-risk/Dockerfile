# ─── Stage 1: Builder ────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS builder

# Install build essentials (git for VCS stamping, ca-certificates for TLS deps)
RUN apk add --no-cache git ca-certificates

WORKDIR /build

# Download dependencies first so this layer is cached unless go.mod/go.sum change
COPY packages/platform/ packages/platform/
COPY services/fraud-risk/go.mod services/fraud-risk/go.sum services/fraud-risk/
WORKDIR /build/services/fraud-risk
RUN go mod download && go mod verify

# Copy the rest of the source
COPY services/fraud-risk/ .

# Build a statically-linked, stripped binary
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build \
      -ldflags="-w -s -extldflags '-static'" \
      -o /out/server \
      ./cmd/server

# ─── Stage 2: Runtime ─────────────────────────────────────────────────────────
FROM alpine:3.20

# ca-certificates  → outbound HTTPS calls (evidence ledger, etc.)
# tzdata           → correct timezone handling in logs/timestamps
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app

# Copy the compiled binary
COPY --from=builder /out/server ./server

# Copy SQL migrations so the service image is self-contained
COPY services/fraud-risk/migrations/ ./migrations/

# Ensure the binary is owned by the non-root user
RUN chown -R appuser:appgroup /app

USER appuser

# HTTP REST Gateway | gRPC
EXPOSE 8090 50061

HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://localhost:8090/health || exit 1

ENTRYPOINT ["./server"]
