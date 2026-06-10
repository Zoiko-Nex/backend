FROM golang:1.25-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /product-catalogue-commercial ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /product-catalogue-commercial .
COPY migrations/ ./migrations/
COPY .env .
EXPOSE 8082 50053
CMD ["./product-catalogue-commercial"]
