FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/finance-fabric-ledger/go.mod services/finance-fabric-ledger/go.sum services/finance-fabric-ledger/
WORKDIR /build/services/finance-fabric-ledger
RUN go mod download
COPY services/finance-fabric-ledger/ .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/finance-fabric-ledger/migrations/ ./migrations/
EXPOSE 8084 50055
ENTRYPOINT ["./server"]
