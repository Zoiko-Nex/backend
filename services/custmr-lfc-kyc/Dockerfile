FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /bin/custmr-lfc-kyc ./cmd/server

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /bin/custmr-lfc-kyc ./custmr-lfc-kyc
COPY migrations/ ./migrations/

RUN chown -R appuser:appgroup /app
USER appuser

EXPOSE 8091 50059

ENTRYPOINT ["./custmr-lfc-kyc"]

