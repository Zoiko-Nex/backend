package normalised

import (
	"errors"
	"time"
)

var (
	ErrNotFound             = errors.New("normalised record not found")
	ErrAlreadyRated         = errors.New("normalised record is already rated")
	ErrNotPendingRating     = errors.New("normalised record is not in PENDING_RATING status")
	ErrMissingSubscriberID  = errors.New("subscriber_id is required for normalised record")
	ErrMissingAccountID     = errors.New("account_id is required for normalised record")
	ErrMissingCustomerID    = errors.New("customer_id is required for normalised record")
)

const (
	StatusPendingRating = "PENDING_RATING"
	StatusRated         = "RATED"
	StatusSuspended     = "SUSPENDED"
	StatusLateUsage     = "LATE_USAGE"
	StatusRecycled      = "RECYCLED"

	ChargingModelOnline  = "ONLINE"
	ChargingModelOffline = "OFFLINE"
	ChargingModelHybrid  = "HYBRID"
)

var validUsageTypes = map[string]bool{
	"DATA": true, "VOICE_MO": true, "VOICE_MT": true,
	"SMS_MO": true, "SMS_MT": true, "MMS": true,
	"ILD_VOICE": true, "ROAMING_DATA": true, "ROAMING_VOICE": true,
	"IOT": true, "API_CALL": true, "ACTIVATION": true, "DEVICE_PROTECTION": true,
}

type NormalisedRecord struct {
	ID                  string     `json:"id"`
	RawRecordID         string     `json:"raw_record_id"`
	TenantID            string     `json:"tenant_id"`
	BrandID             string     `json:"brand_id"`
	DataResidencyRegion string     `json:"data_residency_region"`
	JurisdictionCode    string     `json:"jurisdiction_code"`
	SubscriberID        string     `json:"subscriber_id"`
	AccountID           string     `json:"account_id"`
	CustomerID          string     `json:"customer_id"`
	ProductID           string     `json:"product_id,omitempty"`
	CatalogVersionID    string     `json:"catalog_version_id"`
	UsageType           string     `json:"usage_type"`
	ChargingModel       string     `json:"charging_model"`
	Quantity            float64    `json:"quantity"`
	QuantityUnit        string     `json:"quantity_unit"`
	UsageStartAt        time.Time  `json:"usage_start_at"`
	UsageEndAt          *time.Time `json:"usage_end_at,omitempty"`
	Status              string     `json:"status"`
	CorrelationID       string     `json:"correlation_id,omitempty"`
	CausationID         string     `json:"causation_id,omitempty"`
	TraceID             string     `json:"trace_id,omitempty"`
	EvidenceID          string     `json:"evidence_id,omitempty"`
	Version             int        `json:"version"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

func New(
	rawRecordID, tenantID, brandID, region, jurisdictionCode,
	subscriberID, accountID, customerID, productID, catalogVersionID,
	usageType, chargingModel, quantityUnit,
	correlationID, causationID, traceID string,
	quantity float64,
	usageStartAt time.Time, usageEndAt *time.Time,
	isLate bool,
) (*NormalisedRecord, error) {
	if subscriberID == "" {
		return nil, ErrMissingSubscriberID
	}
	if accountID == "" {
		return nil, ErrMissingAccountID
	}
	if customerID == "" {
		return nil, ErrMissingCustomerID
	}
	if chargingModel == "" {
		chargingModel = ChargingModelOffline
	}
	if quantityUnit == "" {
		quantityUnit = defaultUnit(usageType)
	}
	if brandID == "" {
		brandID = "00000000-0000-0000-0000-000000000000"
	}
	status := StatusPendingRating
	if isLate {
		status = StatusLateUsage
	}
	return &NormalisedRecord{
		RawRecordID: rawRecordID, TenantID: tenantID, BrandID: brandID,
		DataResidencyRegion: region, JurisdictionCode: jurisdictionCode,
		SubscriberID: subscriberID, AccountID: accountID, CustomerID: customerID,
		ProductID: productID, CatalogVersionID: catalogVersionID,
		UsageType: usageType, ChargingModel: chargingModel,
		Quantity: quantity, QuantityUnit: quantityUnit,
		UsageStartAt: usageStartAt, UsageEndAt: usageEndAt,
		Status: status, Version: 1,
		CorrelationID: correlationID, CausationID: causationID, TraceID: traceID,
	}, nil
}

func defaultUnit(usageType string) string {
	switch usageType {
	case "DATA", "ROAMING_DATA", "IOT":
		return "BYTES"
	case "VOICE_MO", "VOICE_MT", "ILD_VOICE", "ROAMING_VOICE":
		return "SECONDS"
	case "SMS_MO", "SMS_MT", "MMS", "API_CALL":
		return "MESSAGES"
	default:
		return "UNITS"
	}
}
