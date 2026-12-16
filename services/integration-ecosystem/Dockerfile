FROM golang:1.25-alpine AS builder

WORKDIR /build

COPY packages/platform/ packages/platform/
COPY services/integration-ecosystem/ services/integration-ecosystem/

WORKDIR /build/services/integration-ecosystem
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/integration-ecosystem/migrations/ ./migrations/
# Captured provider answers: the certification readiness report counts them.
COPY services/integration-ecosystem/internal/adapter/nexus/testdata/ ./internal/adapter/nexus/testdata/
COPY services/integration-ecosystem/internal/adapter/transatel/testdata/ ./internal/adapter/transatel/testdata/

RUN chown -R appuser:appgroup /app
USER appuser

EXPOSE 8097 50067

HEALTHCHECK --interval=20s --timeout=5s --start-period=10s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:8097/health || exit 1

ENTRYPOINT ["./server"]
