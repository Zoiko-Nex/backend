package mapper

import (
	"time"

	"zoikonex/product-catalogue-commercial/internal/delivery/http/dto"
	"zoikonex/product-catalogue-commercial/internal/domain/offer"
	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

func MapToProductResponse(p *product.Product) dto.ProductResponse {
	if p == nil {
		return dto.ProductResponse{}
	}
	return dto.ProductResponse{
		CatalogBaseResponse: dto.CatalogBaseResponse{
			ID:        p.ProductID,
			Status:    p.Status,
			CreatedAt: &p.CreatedAt,
			UpdatedAt: &p.UpdatedAt,
		},
		ProductName:     p.ProductName,
		ProductType:     p.ProductType,
		ChargingModel:   p.ChargingModel,
		ChargeStructure: p.ChargeStructure,
		CurrencyCode:    p.CurrencyCode,
		TaxCategory:     p.TaxCategory,
		EffectiveFrom:   &p.EffectiveFrom,

		CarrierMappingState: p.Mapping.State,
		Sellable:            p.Mapping.Sellable(),
	}
}

func missingConditions(p *product.Product) []string {
	mc := p.Mapping.MissingConditions()
	if mc == nil {
		mc = []string{}
	}
	return mc
}

// MapToCarrierMappingResponse maps a product's carrier mapping.
func MapToCarrierMappingResponse(p *product.Product) dto.CarrierMappingResponse {
	if p == nil {
		return dto.CarrierMappingResponse{}
	}
	m := p.Mapping
	return dto.CarrierMappingResponse{
		ProductID:           p.ProductID,
		InternalSKU:         m.InternalSKU,
		CarrierCode:         m.CarrierCode,
		BillingCode:         m.BillingCode,
		CarrierMappingState: m.State,
		Sellable:            m.Sellable(),
		MissingConditions:   missingConditions(p),
		CarrierProof: dto.CarrierProofResponse{
			Reference: m.CarrierProofRef, RecordedAt: m.CarrierProofRecordedAt, RecordedBy: m.CarrierProofRecordedBy,
		},
		MappingVerification: dto.MappingVerificationResponse{VerifiedAt: m.VerifiedAt, VerifiedBy: m.VerifiedBy},
		EndToEndTest: dto.EndToEndTestResponse{
			Result: m.EndToEndResult, Reference: m.EndToEndRef, RecordedAt: m.EndToEndRecordedAt, RecordedBy: m.EndToEndRecordedBy,
		},
		CommercialApproval: dto.CommercialApprovalResponse{
			Reference: m.CommercialApprovalRef, ApprovedAt: m.CommercialApprovedAt, ApprovedBy: m.CommercialApprovedBy,
		},
	}
}

// MapToSellabilityResponse maps whether a product may be sold.
// MapToVerifiedCarrierCodesResponse maps a VERIFIED mapping and its
// fingerprint (issue #230). The caller has already checked the state.
func MapToVerifiedCarrierCodesResponse(p *product.Product, fingerprint string) dto.VerifiedCarrierCodesResponse {
	verifiedAt := ""
	if p.Mapping.VerifiedAt != nil {
		verifiedAt = p.Mapping.VerifiedAt.UTC().Format(time.RFC3339Nano)
	}
	return dto.VerifiedCarrierCodesResponse{
		ProductID:           p.ProductID,
		BrandID:             p.BrandID,
		Status:              p.Status,
		CarrierMappingState: p.Mapping.State,
		CarrierCode:         p.Mapping.CarrierCode,
		BillingCode:         p.Mapping.BillingCode,
		MappingVerifiedAt:   verifiedAt,
		MappingFingerprint:  fingerprint,
		FingerprintVersion:  product.MappingFingerprintVersion,
	}
}

func MapToSellabilityResponse(p *product.Product) dto.SellabilityResponse {
	if p == nil {
		return dto.SellabilityResponse{MissingConditions: []string{}}
	}
	return dto.SellabilityResponse{
		ProductID:           p.ProductID,
		Status:              p.Status,
		CarrierMappingState: p.Mapping.State,
		Sellable:            p.Mapping.Sellable(),
		MissingConditions:   missingConditions(p),
	}
}

func MapToProductList(products []*product.Product) []dto.ProductResponse {
	res := make([]dto.ProductResponse, len(products))
	for i := range products {
		res[i] = MapToProductResponse(products[i])
	}
	return res
}

func MapToOfferResponse(o *offer.Offer) dto.OfferResponse {
	if o == nil {
		return dto.OfferResponse{}
	}
	return dto.OfferResponse{
		CatalogBaseResponse: dto.CatalogBaseResponse{
			ID:        o.OfferID,
			Status:    o.Status,
			CreatedAt: &o.CreatedAt,
			UpdatedAt: &o.UpdatedAt,
		},
		ProductID:        o.ProductID,
		OfferName:        o.OfferName,
		Description:      o.Description,
		EligibilityRules: o.EligibilityRules,
		DiscountRules:    o.DiscountRules,
		ContractRules:    o.ContractRules,
		ValidityDays:     o.ValidityDays,
		EffectiveFrom:    &o.EffectiveFrom,
	}
}

func MapToOfferList(offers []*offer.Offer) []dto.OfferResponse {
	res := make([]dto.OfferResponse, len(offers))
	for i := range offers {
		res[i] = MapToOfferResponse(offers[i])
	}
	return res
}

func MapToPriceRuleResponse(pr *pricerule.PriceRule) dto.PriceRuleResponse {
	if pr == nil {
		return dto.PriceRuleResponse{}
	}
	return dto.PriceRuleResponse{
		CatalogBaseResponse: dto.CatalogBaseResponse{
			ID:        pr.PriceRuleID,
			Status:    "ACTIVE",
			CreatedAt: &pr.CreatedAt,
			UpdatedAt: &pr.UpdatedAt,
		},
		ProductID:        pr.ProductID,
		OfferID:          pr.OfferID,
		AmountMinorUnits: pr.AmountMinorUnits,
		CurrencyCode:     pr.CurrencyCode,
		ChargeStructure:  pr.ChargeStructure,
		BillingPeriod:    pr.BillingPeriod,
		EffectiveFrom:    &pr.EffectiveFrom,
		EffectiveTo:      pr.EffectiveTo,
		JurisdictionCode: pr.JurisdictionCode,
		UsageUnit:        pr.UsageUnit,
		UsageUnitSize:    pr.UsageUnitSize,
	}
}

func MapToPriceRuleList(rules []*pricerule.PriceRule) []dto.PriceRuleResponse {
	res := make([]dto.PriceRuleResponse, len(rules))
	for i := range rules {
		res[i] = MapToPriceRuleResponse(rules[i])
	}
	return res
}
