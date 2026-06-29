FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/custmr-lfc-kyc/go.mod services/custmr-lfc-kyc/go.sum services/custmr-lfc-kyc/
WORKDIR /build/services/custmr-lfc-kyc
RUN go mod download
COPY services/custmr-lfc-kyc/ .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN addgroup -S appgroup && adduser -S appuser -G appgroup
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/custmr-lfc-kyc/migrations/ ./migrations/
USER appuser
EXPOSE 8091 50059
ENTRYPOINT ["./server"]
