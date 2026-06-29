FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/customer-account/go.mod services/customer-account/go.sum services/customer-account/
WORKDIR /build/services/customer-account
RUN go mod download
COPY services/customer-account/ .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/customer-account/migrations/ ./migrations/
COPY services/customer-account/.env .
EXPOSE 8081 50052
ENTRYPOINT ["./server"]
