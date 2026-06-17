FROM golang:1.25-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /dunning-collections-disputes ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /dunning-collections-disputes .
COPY migrations/ ./migrations/
COPY .env .
EXPOSE 8095
CMD ["./dunning-collections-disputes"]
