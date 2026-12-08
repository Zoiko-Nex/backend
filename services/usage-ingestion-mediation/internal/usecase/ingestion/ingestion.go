package ingestion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
	"zoikonex/usage-ingestion-mediation/internal/domain/outbox"
	"zoikonex/usage-ingestion-mediation/internal/domain/rawrecord"
	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
	pgRepo "zoikonex/usage-ingestion-mediation/internal/repository/postgres"
)

type IngestRequest struct {
	TenantID            string          `json:"tenant_id"`
	BrandID             string          `json:"brand_id"`
	DataResidencyRegion string          `json:"data_residency_region"`
	JurisdictionCode    string          `json:"jurisdiction_code"`
	SourceType          string          `json:"source_type"`
	SourceSystem        string          `json:"source_system"`
	FeedBatchID         string          `json:"feed_batch_id"`
	ExternalRecordID    string          `json:"external_record_id"`
	MSISDN              string          `json:"msisdn"`
	IMSI                string          `json:"imsi"`
	ICCID               string          `json:"iccid"`
	SubscriberID        string          `json:"subscriber_id"`
	AccountID           string          `json:"account_id"`
	CustomerID          string          `json:"customer_id"`
	ProductID           string          `json:"product_id"`
	CatalogVersionID    string          `json:"catalog_version_id"`
	UsageType           string          `json:"usage_type"`
	UsageStartAt        time.Time       `json:"usage_start_at"`
	UsageEndAt          *time.Time      `json:"usage_end_at"`
	Quantity            float64         `json:"quantity"`
	QuantityUnit        string          `json:"quantity_unit"`
	ChargingModel       string          `json:"charging_model"`
	RawPayload          json.RawMessage `json:"raw_payload"`
	RawPayloadFormat    string          `json:"raw_payload_format"`
	CorrelationID       string          `json:"correlation_id"`
	CausationID         string          `json:"causation_id"`
	TraceID             string          `json:"trace_id"`
	CreatedBy           string          `json:"created_by"`
}

type IngestResult struct {
	RawRecordID   string `json:"raw_record_id"`
	Status        string `json:"status"` // RECEIVED, NORMALISED, SUSPENDED, DUPLICATE
	NormalisedID  string `json:"normalised_id,omitempty"`
	SuspenseID    string `json:"suspense_id,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
}

// RecycleRequest carries the operator's correction for a suspended record.
// The raw record is immutable: corrected identifiers go on the new normalised
// record and are written into the suspense entry's resolution notes.
type RecycleRequest struct {
	SubscriberID string `json:"subscriber_id"`
	AccountID    string `json:"account_id"`
	CustomerID   string `json:"customer_id"`
	Notes        string `json:"notes"`
	CorrectedBy  string `json:"corrected_by"`
}

var (
	// ErrRecycleInputsMissing: the raw record predates migration 000005 and has
	// no stored quantity, so recycling it would mean inventing usage.
	ErrRecycleInputsMissing = errors.New("raw record has no stored quantity (ingested before mediation inputs were kept); it cannot be recycled, write it off and re-ingest from source")
	// ErrRecycleStillInvalid: the record would fail mediation again, so the
	// suspense entry is left open.
	ErrRecycleStillInvalid  = errors.New("record still fails mediation")
	ErrRecycleNotesRequired = errors.New("notes is required: a recycle must record what was corrected")
)

type Usecase interface {
	Ingest(ctx context.Context, req IngestRequest) (*IngestResult, error)
	Recycle(ctx context.Context, tenantID, suspenseID string, req RecycleRequest) (*IngestResult, error)
	ListNormalised(ctx context.Context, tenantID, status, usageType string, limit, offset int) ([]*normalised.NormalisedRecord, int, error)
}

type usecase struct {
	rawRepo      rawrecord.Repository
	normRepo     normalised.Repository
	suspenseRepo suspense.Repository
	outboxRepo   outbox.Repository
	txMgr        *pgRepo.TxManager
}

func New(
	rawRepo rawrecord.Repository,
	normRepo normalised.Repository,
	suspenseRepo suspense.Repository,
	outboxRepo outbox.Repository,
	txMgr *pgRepo.TxManager,
) Usecase {
	return &usecase{rawRepo: rawRepo, normRepo: normRepo, suspenseRepo: suspenseRepo, outboxRepo: outboxRepo, txMgr: txMgr}
}

func (u *usecase) Ingest(ctx context.Context, req IngestRequest) (*IngestResult, error) {
	// 1. Check for duplicate
	isDup, err := u.rawRepo.IsDuplicate(ctx, req.TenantID, req.ExternalRecordID)
	if err != nil {
		return nil, fmt.Errorf("dedup check: %w", err)
	}

	// 2. Build raw record
	rec, err := rawrecord.New(
		req.TenantID, req.BrandID, req.DataResidencyRegion, req.JurisdictionCode,
		req.SourceType, req.SourceSystem, req.FeedBatchID, req.ExternalRecordID,
		req.MSISDN, req.IMSI, req.ICCID, req.SubscriberID, req.AccountID, req.CustomerID,
		req.CorrelationID, req.CausationID, req.TraceID, req.CreatedBy,
		req.UsageStartAt, req.UsageEndAt, req.RawPayload, req.RawPayloadFormat,
	)
	if err != nil {
		return nil, err
	}
	if isDup {
		rec.Status = rawrecord.StatusDuplicate
	}
	q := req.Quantity
	rec.Quantity = &q
	rec.QuantityUnit = req.QuantityUnit
	rec.ProductID = req.ProductID
	rec.CatalogVersionID = req.CatalogVersionID
	rec.ChargingModel = req.ChargingModel

	var result *IngestResult
	txErr := u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		// 3. Store raw record
		if err := u.rawRepo.Create(ctx, rec); err != nil {
			return fmt.Errorf("store raw record: %w", err)
		}

		if isDup {
			result = &IngestResult{RawRecordID: rec.ID, Status: rawrecord.StatusDuplicate}
			return nil
		}

		// 4. Store dedup entry
		if err := u.rawRepo.StoreDedupEntry(ctx, req.TenantID, req.ExternalRecordID, rec.ID); err != nil {
			return fmt.Errorf("store dedup: %w", err)
		}

		// 5. Mediate: determine usage_type, validate, normalise
		usageType := rawrecord.UsageTypeFromSource(req.SourceType, req.RawPayload)
		failureCode, failureReason := validate(req, usageType)

		if failureCode != "" {
			// Suspend
			rec.Status = rawrecord.StatusSuspended
			rec.Version++
			if err := u.rawRepo.Update(ctx, rec); err != nil {
				return fmt.Errorf("update raw to suspended: %w", err)
			}
			entry := suspense.New(rec.ID, req.TenantID, failureReason, failureCode, req.CorrelationID)
			if err := u.suspenseRepo.Create(ctx, entry); err != nil {
				return fmt.Errorf("create suspense: %w", err)
			}
			result = &IngestResult{
				RawRecordID:   rec.ID,
				Status:        rawrecord.StatusSuspended,
				SuspenseID:    entry.ID,
				FailureReason: failureReason,
			}
			return nil
		}

		// Detect late arrival (usage older than 24h when received)
		isLate := time.Since(req.UsageStartAt) > 24*time.Hour

		norm, err := normalised.New(
			rec.ID, req.TenantID, req.BrandID, req.DataResidencyRegion, req.JurisdictionCode,
			req.SubscriberID, req.AccountID, req.CustomerID,
			req.ProductID, req.CatalogVersionID,
			usageType, req.ChargingModel, req.QuantityUnit,
			req.CorrelationID, req.CausationID, req.TraceID,
			req.Quantity, req.UsageStartAt, req.UsageEndAt, isLate,
		)
		if err != nil {
			// Validation error → suspense
			rec.Status = rawrecord.StatusSuspended
			rec.Version++
			_ = u.rawRepo.Update(ctx, rec)
			entry := suspense.New(rec.ID, req.TenantID, err.Error(), "MEDIATION_VALIDATION_FAILED", req.CorrelationID)
			_ = u.suspenseRepo.Create(ctx, entry)
			result = &IngestResult{
				RawRecordID:   rec.ID,
				Status:        rawrecord.StatusSuspended,
				SuspenseID:    entry.ID,
				FailureReason: err.Error(),
			}
			return nil
		}
		if err := u.normRepo.Create(ctx, norm); err != nil {
			return fmt.Errorf("create normalised: %w", err)
		}

		// Update raw → NORMALISED
		rec.Status = rawrecord.StatusNormalised
		rec.Version++
		if err := u.rawRepo.Update(ctx, rec); err != nil {
			return fmt.Errorf("update raw to normalised: %w", err)
		}

		// Outbox event
		payload, _ := json.Marshal(map[string]any{
			"raw_record_id": rec.ID,
			"normalised_id": norm.ID,
			"tenant_id":     req.TenantID,
			"usage_type":    usageType,
			"status":        norm.Status,
			"subscriber_id": req.SubscriberID,
			"account_id":    req.AccountID,
		})
		_ = u.outboxRepo.Create(ctx, &outbox.OutboxEntry{
			AggregateType: "NormalisedRecord",
			AggregateID:   norm.ID,
			EventType:     "UsageNormalised",
			PayloadJSON:   payload,
			SchemaVersion: "v1",
			TenantID:      req.TenantID,
			BrandID:       req.BrandID,
		})

		result = &IngestResult{
			RawRecordID:  rec.ID,
			Status:       rawrecord.StatusNormalised,
			NormalisedID: norm.ID,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return result, nil
}

func (u *usecase) Recycle(ctx context.Context, tenantID, suspenseID string, rr RecycleRequest) (*IngestResult, error) {
	if strings.TrimSpace(rr.Notes) == "" {
		return nil, ErrRecycleNotesRequired
	}
	entry, err := u.suspenseRepo.GetByID(ctx, tenantID, suspenseID)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		return nil, suspense.ErrNotFound
	}

	raw, err := u.rawRepo.GetByID(ctx, tenantID, entry.RawRecordID)
	if err != nil {
		return nil, fmt.Errorf("load raw record: %w", err)
	}
	if raw == nil {
		return nil, rawrecord.ErrNotFound
	}
	if raw.Quantity == nil {
		return nil, ErrRecycleInputsMissing
	}

	// Operator corrections win; otherwise use what arrived with the record.
	req := IngestRequest{
		TenantID: tenantID, BrandID: raw.BrandID,
		DataResidencyRegion: raw.DataResidencyRegion, JurisdictionCode: raw.JurisdictionCode,
		SourceType: raw.SourceType, SourceSystem: raw.SourceSystem,
		MSISDN: raw.MSISDN, IMSI: raw.IMSI, ICCID: raw.ICCID,
		SubscriberID: firstNonEmpty(rr.SubscriberID, raw.SubscriberID),
		AccountID:    firstNonEmpty(rr.AccountID, raw.AccountID),
		CustomerID:   firstNonEmpty(rr.CustomerID, raw.CustomerID),
		ProductID:    raw.ProductID, CatalogVersionID: raw.CatalogVersionID,
		ChargingModel: raw.ChargingModel,
		Quantity:      *raw.Quantity, QuantityUnit: raw.QuantityUnit,
		UsageStartAt: raw.UsageStartAt, UsageEndAt: raw.UsageEndAt,
		CorrelationID: raw.CorrelationID, CausationID: raw.CausationID, TraceID: raw.TraceID,
	}
	usageType := rawrecord.UsageTypeFromSource(raw.SourceType, raw.RawPayload)
	// Validate before changing any state, so a failed attempt leaves the
	// suspense entry open for another correction.
	if code, reason := validate(req, usageType); code != "" {
		return nil, fmt.Errorf("%w: %s (%s)", ErrRecycleStillInvalid, reason, code)
	}
	isLate := time.Since(req.UsageStartAt) > 24*time.Hour
	norm, err := normalised.New(
		raw.ID, tenantID, req.BrandID, req.DataResidencyRegion, req.JurisdictionCode,
		req.SubscriberID, req.AccountID, req.CustomerID,
		req.ProductID, req.CatalogVersionID,
		usageType, req.ChargingModel, req.QuantityUnit,
		req.CorrelationID, req.CausationID, req.TraceID,
		req.Quantity, req.UsageStartAt, req.UsageEndAt, isLate,
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRecycleStillInvalid, err)
	}

	notes := rr.Notes + recycleCorrectionNote(rr, raw)
	var result *IngestResult
	txErr := u.txMgr.WithinTransaction(ctx, func(ctx context.Context) error {
		if err := entry.Recycle(notes); err != nil {
			return err
		}
		if err := u.suspenseRepo.Update(ctx, entry); err != nil {
			return err
		}
		if err := u.normRepo.Create(ctx, norm); err != nil {
			return fmt.Errorf("create normalised: %w", err)
		}
		raw.Status = rawrecord.StatusRecycled
		raw.Version++
		if err := u.rawRepo.Update(ctx, raw); err != nil {
			return fmt.Errorf("update raw to recycled: %w", err)
		}
		payload, err := json.Marshal(map[string]any{
			"raw_record_id": raw.ID,
			"normalised_id": norm.ID,
			"suspense_id":   entry.ID,
			"tenant_id":     tenantID,
			"usage_type":    usageType,
			"status":        norm.Status,
			"subscriber_id": req.SubscriberID,
			"account_id":    req.AccountID,
			"recycled":      true,
		})
		if err != nil {
			return err
		}
		if err := u.outboxRepo.Create(ctx, &outbox.OutboxEntry{
			AggregateType: "NormalisedRecord",
			AggregateID:   norm.ID,
			EventType:     "UsageNormalised",
			PayloadJSON:   payload,
			SchemaVersion: "v1",
			TenantID:      tenantID,
			BrandID:       req.BrandID,
		}); err != nil {
			return fmt.Errorf("outbox: %w", err)
		}
		result = &IngestResult{
			RawRecordID:  raw.ID,
			Status:       rawrecord.StatusRecycled,
			NormalisedID: norm.ID,
			SuspenseID:   entry.ID,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return result, nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// recycleCorrectionNote records which identifiers the operator changed, since
// the raw record itself keeps the values as received.
func recycleCorrectionNote(rr RecycleRequest, raw *rawrecord.RawRecord) string {
	var parts []string
	add := func(field, newV, oldV string) {
		if newV != "" && newV != oldV {
			parts = append(parts, fmt.Sprintf("%s %q -> %q", field, oldV, newV))
		}
	}
	add("subscriber_id", rr.SubscriberID, raw.SubscriberID)
	add("account_id", rr.AccountID, raw.AccountID)
	add("customer_id", rr.CustomerID, raw.CustomerID)
	if len(parts) == 0 {
		return ""
	}
	by := rr.CorrectedBy
	if by == "" {
		by = "unknown"
	}
	return " [corrected by " + by + ": " + strings.Join(parts, "; ") + "]"
}

func (u *usecase) ListNormalised(ctx context.Context, tenantID, status, usageType string, limit, offset int) ([]*normalised.NormalisedRecord, int, error) {
	records, err := u.normRepo.List(ctx, tenantID, status, usageType, limit, offset)
	if err != nil {
		return nil, 0, err
	}

	// In a real production scenario, we would also fetch the total count.
	// For this sprint, we are using the length of the current batch.
	res := make([]*normalised.NormalisedRecord, 0, len(records))
	for i := range records {
		res = append(res, &records[i])
	}

	return res, len(records), nil
}

// validate checks that a request has the required fields for mediation.
// Returns ("", "") if valid; (failureCode, failureReason) if not.
func validate(req IngestRequest, usageType string) (string, string) {
	if req.SubscriberID == "" && req.MSISDN == "" && req.IMSI == "" && req.ICCID == "" {
		return "MISSING_SUBSCRIBER_ID", "subscriber_id, msisdn, imsi, or iccid is required"
	}
	if req.AccountID == "" {
		return "MISSING_ACCOUNT_ID", "account_id is required for mediation"
	}
	if req.CustomerID == "" {
		return "MISSING_CUSTOMER_ID", "customer_id is required for mediation"
	}
	if usageType == "" {
		return "UNKNOWN_USAGE_TYPE", "could not determine usage_type from source_type"
	}
	return "", ""
}
