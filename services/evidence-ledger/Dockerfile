FROM golang:1.25-alpine AS builder

WORKDIR /build

# Copy shared platform package first (needed for go.mod replace directive)
COPY packages/platform/ packages/platform/

# Copy service sources
COPY services/evidence-ledger/go.mod services/evidence-ledger/go.sum services/evidence-ledger/
COPY services/evidence-ledger/cmd/ services/evidence-ledger/cmd/
COPY services/evidence-ledger/internal/ services/evidence-ledger/internal/

WORKDIR /build/services/evidence-ledger

# Download deps (replace directive resolves to /build/packages/platform)
RUN go mod download

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

# ── Runtime image ────────────────────────────────────────────────────────────
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /out/server ./server

RUN chown -R appuser:appgroup /app
USER appuser

EXPOSE 8093 50056
ENTRYPOINT ["./server"]
