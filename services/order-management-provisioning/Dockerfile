FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /order-management-provisioning ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
RUN addgroup -S appgroup && adduser -S appuser -G appgroup
WORKDIR /app
COPY --from=builder /order-management-provisioning .
COPY migrations/ ./migrations/
COPY .env .
RUN chown -R appuser:appgroup /app
USER appuser
EXPOSE 8083 50054
CMD ["./order-management-provisioning"]
