FROM golang:1.25-alpine AS builder
WORKDIR /build
COPY packages/platform/ packages/platform/
COPY services/dunning-collections-disputes/go.mod services/dunning-collections-disputes/go.sum services/dunning-collections-disputes/
WORKDIR /build/services/dunning-collections-disputes
RUN go mod download
COPY services/dunning-collections-disputes/ .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-w -s" -o /out/server ./cmd/server

FROM alpine:3.20
RUN apk --no-cache add ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/server ./server
COPY services/dunning-collections-disputes/migrations/ ./migrations/
COPY services/dunning-collections-disputes/.env .
EXPOSE 8095
ENTRYPOINT ["./server"]
