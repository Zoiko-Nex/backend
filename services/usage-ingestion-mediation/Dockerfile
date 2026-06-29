FROM golang:1.25-alpine AS builder

WORKDIR /build

COPY packages/platform/ packages/platform/
COPY services/usage-ingestion-mediation/ services/usage-ingestion-mediation/

WORKDIR /build/services/usage-ingestion-mediation
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/usage-ingestion-mediation/migrations/ ./migrations/

RUN chown -R appuser:appgroup /app
USER appuser

EXPOSE 8088

HEALTHCHECK --interval=20s --timeout=5s --start-period=10s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:8088/health || exit 1

ENTRYPOINT ["./server"]
