FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/order-management-provisioning/go.mod services/order-management-provisioning/go.sum services/order-management-provisioning/
WORKDIR /build/services/order-management-provisioning
RUN go mod download
COPY services/order-management-provisioning/ .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/order-management-provisioning/migrations/ ./migrations/
COPY services/order-management-provisioning/.env .
RUN chown -R appuser:appgroup /app
USER appuser
EXPOSE 8083 50054
ENTRYPOINT ["./server"]
