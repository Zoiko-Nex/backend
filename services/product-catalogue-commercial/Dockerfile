FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/product-catalogue-commercial/go.mod services/product-catalogue-commercial/go.sum services/product-catalogue-commercial/
WORKDIR /build/services/product-catalogue-commercial
RUN go mod download
COPY services/product-catalogue-commercial/ .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/product-catalogue-commercial/migrations/ ./migrations/
COPY services/product-catalogue-commercial/.env .
EXPOSE 8082 50053
ENTRYPOINT ["./server"]
