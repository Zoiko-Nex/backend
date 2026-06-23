package mapper

import (
	"zoikonex/usage-ingestion-mediation/internal/delivery/http/dto"
	"zoikonex/usage-ingestion-mediation/internal/domain/normalised"
	"zoikonex/usage-ingestion-mediation/internal/domain/suspense"
)

// ToNormalisedUsageResponse performs a surgical mapping from the internal model to the lean DTO.
// ARCHITECTURE RULE: No reflection (copier/mapstructure) is allowed here. Every field
// must be explicitly mapped to prevent accidental internal data leakage.
func ToNormalisedUsageResponse(m *normalised.NormalisedRecord) dto.NormalisedUsageResponse {
	return dto.NormalisedUsageResponse{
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
