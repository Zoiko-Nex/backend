package rawrecord

import (
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrMissingTenantID   = errors.New("tenant_id is required")
	ErrMissingSourceType = errors.New("source_type is required")
	ErrMissingSourceSys  = errors.New("source_system is required")
	ErrMissingUsageStart = errors.New("usage_start_at is required")
	ErrMissingPayload    = errors.New("raw_payload is required")
	ErrInvalidSourceType = errors.New("unsupported source_type")
	ErrNotFound          = errors.New("raw record not found")
)

const (
	SourceVoice      = "CDR_VOICE"
	SourceData       = "CDR_DATA"
	SourceSMS        = "CDR_SMS"
	SourceMMS        = "CDR_MMS"
	SourceRoaming    = "ROAMING"
	SourceILD        = "ILD"
	SourceIoT        = "IOT"
	SourceNetAPI     = "NETWORK_API"
	SourceESIM       = "ESIM"
	SourceCommercial = "COMMERCIAL"
	SourceActivation = "ACTIVATION_FEE"
	SourceDevice     = "DEVICE_PROTECTION"

	StatusReceived   = "RECEIVED"
	StatusNormalised = "NORMALISED"
	StatusSuspended  = "SUSPENDED"
	StatusRecycled   = "RECYCLED"
	StatusDuplicate  = "DUPLICATE"

	PayloadFormatJSON        = "JSON"
	PayloadFormatXML         = "XML"
	PayloadFormatASN1        = "ASN1_DER"
	PayloadFormatCSV         = "CSV"
	PayloadFormatProprietary = "PROPRIETARY"
)

var validSourceTypes = map[string]bool{
	SourceVoice: true, SourceData: true, SourceSMS: true, SourceMMS: true,
	SourceRoaming: true, SourceILD: true, SourceIoT: true, SourceNetAPI: true,
	SourceESIM: true, SourceCommercial: true, SourceActivation: true, SourceDevice: true,
}

type RawRecord struct {
	ID                   string          `json:"id"`
	TenantID             string          `json:"tenant_id"`
	BrandID              string          `json:"brand_id"`
	DataResidencyRegion  string          `json:"data_residency_region"`
	JurisdictionCode     string          `json:"jurisdiction_code,omitempty"`
	SourceType           string          `json:"source_type"`
	SourceSystem         string          `json:"source_system"`
	FeedBatchID          string          `json:"feed_batch_id,omitempty"`
	ExternalRecordID     string          `json:"external_record_id,omitempty"`
	MSISDN               string          `json:"msisdn,omitempty"`
	IMSI                 string          `json:"imsi,omitempty"`
	ICCID                string          `json:"iccid,omitempty"`
	SubscriberID         string          `json:"subscriber_id,omitempty"`
	AccountID            string          `json:"account_id,omitempty"`
	CustomerID           string          `json:"customer_id,omitempty"`
	UsageStartAt         time.Time       `json:"usage_start_at"`
	UsageEndAt           *time.Time      `json:"usage_end_at,omitempty"`
	ReceivedAt           time.Time       `json:"received_at"`
	RawPayload           json.RawMessage `json:"raw_payload"`
	RawPayloadFormat     string          `json:"raw_payload_format"`
	Status               string          `json:"status"`
	CorrelationID        string          `json:"correlation_id,omitempty"`
	CausationID          string          `json:"causation_id,omitempty"`
	TraceID              string          `json:"trace_id,omitempty"`
	EvidenceID           string          `json:"evidence_id,omitempty"`
	Version              int             `json:"version"`
	CreatedBy            string          `json:"created_by"`
	CreatedAt            time.Time       `json:"created_at"`

	// Mediation inputs as received with the record. Quantity is nil for rows
	// stored before migration 000005; such rows cannot be recycled.
	Quantity         *float64 `json:"quantity,omitempty"`
	QuantityUnit     string   `json:"quantity_unit,omitempty"`
	ProductID        string   `json:"product_id,omitempty"`
	CatalogVersionID string   `json:"catalog_version_id,omitempty"`
	ChargingModel    string   `json:"charging_model,omitempty"`
}

func New(
	tenantID, brandID, region, jurisdictionCode,
	sourceType, sourceSystem, feedBatchID, externalRecordID,
	msisdn, imsi, iccid, subscriberID, accountID, customerID,
	correlationID, causationID, traceID, createdBy string,
	usageStartAt time.Time, usageEndAt *time.Time,
	payload json.RawMessage, payloadFormat string,
) (*RawRecord, error) {
	if tenantID == "" {
		return nil, ErrMissingTenantID
	}
	if sourceType == "" {
		return nil, ErrMissingSourceType
	}
	if !validSourceTypes[sourceType] {
		return nil, ErrInvalidSourceType
	}
	if sourceSystem == "" {
		return nil, ErrMissingSourceSys
	}
	if usageStartAt.IsZero() {
		return nil, ErrMissingUsageStart
	}
	if len(payload) == 0 {
		return nil, ErrMissingPayload
	}
	if payloadFormat == "" {
		payloadFormat = PayloadFormatJSON
	}
	if brandID == "" {
		brandID = "00000000-0000-0000-0000-000000000000"
	}
	if region == "" {
		region = "us-east-1"
	}
	if createdBy == "" {
		createdBy = "SYSTEM"
	}
	return &RawRecord{
		TenantID: tenantID, BrandID: brandID,
		DataResidencyRegion: region, JurisdictionCode: jurisdictionCode,
		SourceType: sourceType, SourceSystem: sourceSystem,
		FeedBatchID: feedBatchID, ExternalRecordID: externalRecordID,
		MSISDN: msisdn, IMSI: imsi, ICCID: iccid,
		SubscriberID: subscriberID, AccountID: accountID, CustomerID: customerID,
		UsageStartAt: usageStartAt, UsageEndAt: usageEndAt,
		RawPayload: payload, RawPayloadFormat: payloadFormat,
		Status: StatusReceived, Version: 1,
		CorrelationID: correlationID, CausationID: causationID,
		TraceID: traceID, CreatedBy: createdBy,
	}, nil
}

// UsageTypeFromSource maps source_type to normalised usage_type.
func UsageTypeFromSource(sourceType string, payload json.RawMessage) string {
	switch sourceType {
	case SourceVoice:
		return "VOICE_MO"
	case SourceData:
		return "DATA"
	case SourceSMS:
		return "SMS_MO"
	case SourceMMS:
		return "MMS"
	case SourceRoaming:
		// inspect payload for roaming type if present
		var p struct{ UsageType string `json:"usage_type"` }
		if json.Unmarshal(payload, &p) == nil && p.UsageType == "VOICE" {
			return "ROAMING_VOICE"
		}
		return "ROAMING_DATA"
	case SourceILD:
		return "ILD_VOICE"
	case SourceIoT:
		return "IOT"
	case SourceNetAPI:
		return "API_CALL"
	case SourceESIM, SourceActivation:
		return "ACTIVATION"
	case SourceDevice:
		return "DEVICE_PROTECTION"
	case SourceCommercial:
		var p struct{ UsageType string `json:"usage_type"` }
		if json.Unmarshal(payload, &p) == nil && p.UsageType != "" {
			return p.UsageType
		}
		return "API_CALL"
	default:
		return "DATA"
	}
}
