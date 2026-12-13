package mapper

import (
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
