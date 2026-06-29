FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/reporting-regulatory/go.mod services/reporting-regulatory/go.sum services/reporting-regulatory/
WORKDIR /build/services/reporting-regulatory
RUN go mod download
COPY services/reporting-regulatory/ .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget
WORKDIR /app
COPY --from=builder /out/server ./server
EXPOSE 8098 50068
ENTRYPOINT ["./server"]
