module github.com/zoiko/zoikonex/services/billing-invoice

go 1.25.0

require (
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.5.5
	github.com/zoiko/zoikonex/packages/platform v0.0.0
)

replace github.com/zoiko/zoikonex/packages/platform => ../../packages/platform
