# BUILD STAGE
FROM golang:1.25.0-alpine AS builder

WORKDIR /app
COPY . .
RUN go build -o /ai-service cmd/server/main.go

# FINAL STAGE
FROM alpine:latest
WORKDIR /
COPY --from=builder /ai-service /ai-service

EXPOSE 8096
ENTRYPOINT ["/ai-service"]
