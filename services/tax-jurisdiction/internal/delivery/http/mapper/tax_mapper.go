package mapper

import (
	"zoikonex/tax-jurisdiction/internal/delivery/http/dto"
	"zoikonex/tax-jurisdiction/internal/domain/exemption"
	"zoikonex/tax-jurisdiction/internal/domain/jurisdiction"
	"zoikonex/tax-jurisdiction/internal/domain/taxdecision"
)

func MapToTaxDecisionResponse(d *taxdecision.TaxDecision) *dto.TaxDecisionResponse {
	if d == nil {
		return nil
	}
	breakdown := make([]dto.BreakdownResponse, len(d.Breakdown))
	for i, b := range d.Breakdown {
		breakdown[i] = dto.BreakdownResponse{
			Name:             b.Name,
			RateBps:          b.RateBps,
			AmountMinorUnits: b.AmountMinorUnits,
		}
	}
	return &dto.TaxDecisionResponse{
		ID:                      d.ID,
		JurisdictionCode:        d.JurisdictionCode,
		CountryCode:             d.CountryCode,
		TaxCategory:             d.TaxCategory,
		TaxableAmountMinorUnits: d.TaxableAmountMinorUnits,
		TaxAmountMinorUnits:     d.TaxAmountMinorUnits,
		CurrencyCode:            d.CurrencyCode,
		Breakdown:               breakdown,
		IsFallback:              d.IsFallback,
		ExemptionID:             d.ExemptionID,
		DecidedAt:               d.DecidedAt,
	}
}

func MapToTaxDecisionList(decisions []taxdecision.TaxDecision) []*dto.TaxDecisionResponse {
	res := make([]*dto.TaxDecisionResponse, len(decisions))
	for i := range decisions {
		res[i] = MapToTaxDecisionResponse(&decisions[i])
	}
	return res
}

func MapToPolicyResponse(p *jurisdiction.JurisdictionPolicy) *dto.PolicyResponse {
	if p == nil {
		return nil
	}
	// Convert CategoryMap to map[string]any for the wire
	catMap := make(map[string]any)
	for k, v := range p.TaxCategoryMap {
		catMap[k] = v
	}
	return &dto.PolicyResponse{
		ID:                  p.ID,
		JurisdictionCode:    p.JurisdictionCode,
		CountryCode:         p.CountryCode,
		ProviderName:        p.ProviderName,
		PolicyVersion:       p.PolicyVersion,
		TaxCategoryMap:      catMap,
		CurrencyCode:        p.CurrencyCode,
		InvoiceLanguageCode: p.InvoiceLanguageCode,
		Status:              p.Status,
		EffectiveFrom:       p.EffectiveFrom,
		EffectiveTo:         p.EffectiveTo,
	}
}

func MapToPolicyList(policies []jurisdiction.JurisdictionPolicy) []*dto.PolicyResponse {
	res := make([]*dto.PolicyResponse, len(policies))
	for i := range policies {
		res[i] = MapToPolicyResponse(&policies[i])
	}
	return res
}

func MapToExemptionResponse(e *exemption.Exemption) *dto.ExemptionResponse {
	if e == nil {
		return nil
	}
	return &dto.ExemptionResponse{
		ID:               e.ID,
		CustomerID:       e.CustomerID,
		JurisdictionCode: e.JurisdictionCode,
		TaxCategory:      e.TaxCategory,
		CertificateRef:   e.CertificateRef,
		ExemptionReason:  e.ExemptionReason,
		Status:           e.Status,
		ValidFrom:        e.ValidFrom,
		ValidTo:          e.ValidTo,
	}
}

func MapToExemptionList(exemptions []exemption.Exemption) []*dto.ExemptionResponse {
	res := make([]*dto.ExemptionResponse, len(exemptions))
	for i := range exemptions {
		res[i] = MapToExemptionResponse(&exemptions[i])
	}
	return res
}
