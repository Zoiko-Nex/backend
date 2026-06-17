FROM golang:1.25-alpine AS builder

WORKDIR /build

# Copy all code
COPY go.work ./
COPY packages/platform/ packages/platform/
COPY services/evidence-ledger/ services/evidence-ledger/

WORKDIR /build/services/evidence-ledger
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/evidence-ledger/migrations/ ./migrations/

RUN chown -R appuser:appgroup /app
USER appuser

EXPOSE 8093 50056
ENTRYPOINT ["./server"]
