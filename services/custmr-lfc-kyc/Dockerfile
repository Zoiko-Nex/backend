FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /bin/custmr-lfc-kyc ./cmd/server

FROM alpine:3.20

RUN addgroup -S appgroup && adduser -S appuser -G appgroup

COPY --from=builder /bin/custmr-lfc-kyc /usr/local/bin/custmr-lfc-kyc

USER appuser

EXPOSE 8084 50055

ENTRYPOINT ["custmr-lfc-kyc"]
