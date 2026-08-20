package mapper

import (
	"zoikonex/usage-ingestion-mediation/internal/delivery/http/dto"
	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
	domRating "zoikonex/usage-ingestion-mediation/internal/domain/rating"
	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
)

// ToNormalisedUsageResponse performs a surgical mapping from the internal model to the lean DTO.
// ARCHITECTURE RULE: No reflection (copier/mapstructure) is allowed here. Every field
// must be explicitly mapped to prevent accidental internal data leakage.
func ToNormalisedUsageResponse(m *normalised.NormalisedRecord) dto.NormalisedUsageResponse {
	return dto.NormalisedUsageResponse{
		ID:           m.ID,
		SubscriberID: m.SubscriberID,
		UsageType:    m.UsageType,
		Quantity:     m.Quantity,
		Unit:         m.QuantityUnit,
		StartAt:      m.UsageStartAt,
		EndAt:        m.UsageEndAt,
		Status:       m.Status,
		// RatedAmount and RoamingPartner would be fetched/joined by the usecase if needed.
		// For now, they remain nil (suppressed by omitempty).
	}
}

// ToNormalisedUsageListResponse maps a batch of records with pre-allocation to prevent GC spikes.
func ToNormalisedUsageListResponse(records []*normalised.NormalisedRecord, offset, limit, total int, requestID, version string) dto.NormalisedUsageListResponse {
	data := make([]dto.NormalisedUsageResponse, 0, len(records))
	for _, r := range records {
		data = append(data, ToNormalisedUsageResponse(r))
	}

	return dto.NormalisedUsageListResponse{
		Data: data,
		Pagination: dto.PaginationMeta{
			Offset:  offset,
			Limit:   limit,
			Total:   total,
			HasMore: (offset + len(records)) < total,
		},
		Meta: dto.ResponseMeta{
			RequestID:      requestID,
			ServiceVersion: version,
			RecordCount:    len(data),
		},
	}
}

// ToSuspenseItemResponse maps a quarantined record for the internal ops API.
func ToSuspenseItemResponse(s *suspense.SuspenseEntry) dto.SuspenseItemResponse {
	return dto.SuspenseItemResponse{
		ID:             s.ID,
		SuspenseCode:   s.FailureCode,
		SuspenseReason: s.FailureReason,
		SuspendedAt:    s.CreatedAt,
		// SubscriberID is redacting internal identifiers but keeping public ones if available.
	}
}

// ToSuspenseListResponse maps a batch of suspense items with paginated metadata.
func ToSuspenseListResponse(items []*suspense.SuspenseEntry, offset, limit, total int, requestID, version string) dto.SuspenseListResponse {
	data := make([]dto.SuspenseItemResponse, 0, len(items))
	for _, i := range items {
		data = append(data, ToSuspenseItemResponse(i))
	}

	return dto.SuspenseListResponse{
		Data: data,
		Pagination: dto.PaginationMeta{
			Offset:  offset,
			Limit:   limit,
			Total:   total,
			HasMore: (offset + len(items)) < total,
		},
		Meta: dto.ResponseMeta{
			RequestID:      requestID,
			ServiceVersion: version,
			RecordCount:    len(data),
		},
	}
}

// ToRatedUsageResponse maps a rated CDR to its external DTO.
//
// TenantID, BrandID, RawRecordID, CorrelationID and RatedBy are deliberately
// not carried across: they are internal audit identifiers, and the DTO has no
// field for them so a future edit cannot leak one by accident.
func ToRatedUsageResponse(r *domRating.RatedRecord) dto.RatedUsageResponse {
	if r == nil {
		return dto.RatedUsageResponse{}
	}
	return dto.RatedUsageResponse{
		ID:           r.ID,
		NormalisedID: r.NormalisedID,
		UsageType:    r.UsageType,

		IsBillable:        r.IsBillable,
		NonBillableReason: r.NonBillableReason,

		ProductID:        r.ProductID,
		CatalogVersionID: r.CatalogVersionID,
		ChargeCode:       r.ChargeCode,

		AllowanceID:       r.AllowanceID,
		AllowanceConsumed: r.AllowanceConsumed,
		AllowanceUnit:     r.AllowanceUnit,

		RatePerUnit:            r.RatePerUnit,
		QuantityRated:          r.QuantityRated,
		ChargeAmountMinorUnits: r.ChargeAmountMinorUnits,
		CurrencyCode:           r.CurrencyCode,

		TaxCategory:         r.TaxCategory,
		TaxRateBps:          r.TaxRateBps,
		TaxAmountMinorUnits: r.TaxAmountMinorUnits,

		PartnerCostMinorUnits: r.PartnerCostMinorUnits,
		PartnerCurrencyCode:   r.PartnerCurrencyCode,
		PartnerID:             r.PartnerID,

		JurisdictionCode: r.JurisdictionCode,
		EvidenceID:       r.EvidenceID,
		RatedAt:          r.RatedAt,
		Version:          r.Version,
	}
}

// ToRatedUsageListResponse wraps rated records in the standard paginated envelope.
func ToRatedUsageListResponse(records []domRating.RatedRecord, offset, limit, total int, requestID, version string) dto.RatedUsageListResponse {
	items := make([]dto.RatedUsageResponse, 0, len(records))
	for i := range records {
		items = append(items, ToRatedUsageResponse(&records[i]))
	}
	return dto.RatedUsageListResponse{
		Data: items,
		Pagination: dto.PaginationMeta{
			Offset:  offset,
			Limit:   limit,
			Total:   total,
			HasMore: offset+len(items) < total,
		},
		Meta: dto.ResponseMeta{
			RequestID:      requestID,
			ServiceVersion: version,
			RecordCount:    len(items),
		},
	}
}
