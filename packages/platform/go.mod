module github.com/zoiko/zoikonex/packages/platform

go 1.25.0

require (
	github.com/google/uuid v1.6.0
	github.com/segmentio/kafka-go v0.4.51
	go.opentelemetry.io/otel v1.43.0
	go.opentelemetry.io/otel/sdk v1.43.0
	go.opentelemetry.io/otel/trace v1.43.0
	go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp v1.43.0
	go.opentelemetry.io/otel/exporters/stdout/stdouttrace v1.43.0
	github.com/prometheus/client_golang v1.20.5
	google.golang.org/grpc v1.81.1
)

require (
	github.com/klauspost/compress v1.17.9 // indirect
	github.com/pierrec/lz4/v4 v4.1.21 // indirect
	github.com/stretchr/testify v1.10.0 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
)
