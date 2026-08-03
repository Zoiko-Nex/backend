package postgres

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"zoikonex/identity-tenancy/internal/domain/audit"
)

type auditTrailRepository struct {
	pool *pgxpool.Pool
}

func NewAuditTrailRepository(pool *pgxpool.Pool) audit.AuditTrailRepository {
	return &auditTrailRepository{pool: pool}
}

func (r *auditTrailRepository) Create(ctx context.Context, log *audit.AuditTrail) error {
	db := GetQueryer(ctx, r.pool)

	timestamp := log.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}

	query := `
		INSERT INTO audit.audit_trails (id, tenant_id, event_type, actor_id, actor_type, client_ip, user_agent, payload_json, row_signature, timestamp)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4::uuid, $5, $6, $7, $8::jsonb, $9, $10)
		RETURNING id, timestamp
	`

	err := db.QueryRow(ctx, query,
		log.ID,
		log.TenantID,
		log.EventType,
		log.ActorID,
		log.ActorType,
		log.ClientIP,
		log.UserAgent,
		log.PayloadJSON,
		log.RowSignature,
		timestamp,
	).Scan(&log.ID, &log.Timestamp)

	if err != nil {
		return fmt.Errorf("failed to append audit log: %w", err)
	}

	return nil
}

func (r *auditTrailRepository) CreateChained(ctx context.Context, tenantID string, build func(precedingSig string) (*audit.AuditTrail, error)) (*audit.AuditTrail, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin audit chain transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op once committed

	// Serialize concurrent writers for this tenant only (hashtext(tenantID)
	// keys the lock), for the duration of this transaction — auto-released
	// on commit/rollback. Without this, two concurrent transactions could
	// both read the same "current last row" below and both insert, forking
	// the hash chain.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, tenantID); err != nil {
		return nil, fmt.Errorf("failed to acquire audit chain lock: %w", err)
	}

	var precedingSig string
	err = tx.QueryRow(ctx, `
		SELECT row_signature FROM audit.audit_trails
		WHERE tenant_id = $1::uuid
		ORDER BY timestamp DESC, id DESC
		LIMIT 1
	`, tenantID).Scan(&precedingSig)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed to read preceding audit signature: %w", err)
		}
		// First audit row ever written for this tenant.
		precedingSig = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	}

	log, err := build(precedingSig)
	if err != nil {
		return nil, err
	}

	timestamp := log.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO audit.audit_trails (id, tenant_id, event_type, actor_id, actor_type, client_ip, user_agent, payload_json, row_signature, timestamp)
		VALUES (COALESCE(NULLIF($1, '')::uuid, gen_random_uuid()), $2::uuid, $3, $4::uuid, $5, $6, $7, $8::jsonb, $9, $10)
		RETURNING id, timestamp
	`,
		log.ID, log.TenantID, log.EventType, log.ActorID, log.ActorType,
		log.ClientIP, log.UserAgent, log.PayloadJSON, log.RowSignature, timestamp,
	).Scan(&log.ID, &log.Timestamp)
	if err != nil {
		return nil, fmt.Errorf("failed to append audit log: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit audit chain transaction: %w", err)
	}

	return log, nil
}

func (r *auditTrailRepository) List(
	ctx context.Context,
	tenantID, actorID, eventType string,
	startTime, endTime time.Time,
	limit int,
	cursor string,
) ([]audit.AuditTrail, string, error) {
	db := GetQueryer(ctx, r.pool)

	if limit <= 0 {
		limit = 50
	}

	// We append 1 extra row to see if there is a next page
	queryLimit := limit + 1

	var conditions []string
	var args []any
	argIdx := 1

	conditions = append(conditions, fmt.Sprintf("tenant_id = $%d::uuid", argIdx))
	args = append(args, tenantID)
	argIdx++

	if !startTime.IsZero() {
		conditions = append(conditions, fmt.Sprintf("timestamp >= $%d", argIdx))
		args = append(args, startTime)
		argIdx++
	}

	if !endTime.IsZero() {
		conditions = append(conditions, fmt.Sprintf("timestamp <= $%d", argIdx))
		args = append(args, endTime)
		argIdx++
	}

	if actorID != "" {
		conditions = append(conditions, fmt.Sprintf("actor_id = $%d::uuid", argIdx))
		args = append(args, actorID)
		argIdx++
	}

	if eventType != "" {
		conditions = append(conditions, fmt.Sprintf("event_type = $%d", argIdx))
		args = append(args, eventType)
		argIdx++
	}

	// Decode Keyset Pagination Cursor: Sort DESC (Newest First)
	if cursor != "" {
		cursorTime, cursorID, err := decodeCursor(cursor)
		if err == nil {
			conditions = append(conditions, fmt.Sprintf("(timestamp < $%d OR (timestamp = $%d AND id < $%d::uuid))", argIdx, argIdx+1, argIdx+2))
			args = append(args, cursorTime, cursorTime, cursorID)
			argIdx += 3
		}
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	query := fmt.Sprintf(`
		SELECT id, tenant_id, event_type, actor_id, actor_type, client_ip, user_agent, payload_json, row_signature, timestamp
		FROM audit.audit_trails
		%s
		ORDER BY timestamp DESC, id DESC
		LIMIT %d
	`, whereClause, queryLimit)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("failed to query audit trails: %w", err)
	}
	defer rows.Close()

	var logs []audit.AuditTrail
	for rows.Next() {
		var l audit.AuditTrail
		var idUUID, tenantUUID, actorUUID string
		err := rows.Scan(
			&idUUID,
			&tenantUUID,
			&l.EventType,
			&actorUUID,
			&l.ActorType,
			&l.ClientIP,
			&l.UserAgent,
			&l.PayloadJSON,
			&l.RowSignature,
			&l.Timestamp,
		)
		if err != nil {
			return nil, "", fmt.Errorf("failed to scan audit trail row: %w", err)
		}
		l.ID = idUUID
		l.TenantID = tenantUUID
		l.ActorID = actorUUID
		logs = append(logs, l)
	}

	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("error during audit trails row iteration: %w", err)
	}

	nextCursor := ""
	if len(logs) > limit {
		// We have a next page!
		nextCursorLog := logs[limit-1]
		nextCursor = encodeCursor(nextCursorLog.Timestamp, nextCursorLog.ID)
		logs = logs[:limit]
	}

	return logs, nextCursor, nil
}

func encodeCursor(t time.Time, id string) string {
	str := fmt.Sprintf("%s,%s", t.Format(time.RFC3339Nano), id)
	return base64.StdEncoding.EncodeToString([]byte(str))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	decodedBytes, err := base64.StdEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", err
	}

	parts := strings.SplitN(string(decodedBytes), ",", 2)
	if len(parts) != 2 {
		return time.Time{}, "", errors.New("invalid cursor format")
	}

	t, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return time.Time{}, "", err
	}

	return t, parts[1], nil
}
