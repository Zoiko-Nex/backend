package mapper

import (
	"zoikonex/integration-ecosystem/internal/delivery/http/dto"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
)

func MapTestSubscriber(s guardrail.TestSubscriber) dto.TestSubscriberResponse {
	return dto.TestSubscriberResponse{
		TestSubscriberID: s.TestSubscriberID, IdentifierType: string(s.IdentifierType),
		IdentifierLast4: s.Last4, Label: s.Label, ExpiresAt: s.ExpiresAt,
		CreatedAt: s.CreatedAt, CreatedBy: s.CreatedBy,
	}
}

func MapTestSubscribers(in []guardrail.TestSubscriber) []dto.TestSubscriberResponse {
	out := make([]dto.TestSubscriberResponse, 0, len(in))
	for _, s := range in {
		out = append(out, MapTestSubscriber(s))
	}
	return out
}

func MapRatePolicy(p guardrail.RatePolicy) dto.RatePolicyResponse {
	return dto.RatePolicyResponse{
		RatePolicyID: p.RatePolicyID, PolicyName: p.PolicyName, Scope: p.Scope, AppliesTo: p.AppliesTo,
		MaxRequests: p.MaxRequests, WindowSeconds: p.WindowSeconds, MinIntervalSeconds: p.MinIntervalSeconds,
		SourceReference: p.SourceReference, Version: p.Version, UpdatedAt: p.UpdatedAt, UpdatedBy: p.UpdatedBy,
	}
}

func MapRatePolicies(in []guardrail.RatePolicy) []dto.RatePolicyResponse {
	out := make([]dto.RatePolicyResponse, 0, len(in))
	for _, p := range in {
		out = append(out, MapRatePolicy(p))
	}
	return out
}

func MapBrandAuthorization(a guardrail.BrandAuthorization) dto.BrandAuthorizationResponse {
	r := dto.BrandAuthorizationResponse{
		BrandAuthorizationID: a.BrandAuthorizationID, AuthorizedBrand: a.BrandID,
		AuthorizationReference: a.AuthorizationReference, AuthorizedOn: a.AuthorizedOn.Format("2006-01-02"),
		CreatedAt: a.CreatedAt, CreatedBy: a.CreatedBy,
	}
	if a.ExpiresOn != nil {
		r.ExpiresOn = a.ExpiresOn.Format("2006-01-02")
	}
	return r
}

func MapBrandAuthorizations(in []guardrail.BrandAuthorization) []dto.BrandAuthorizationResponse {
	out := make([]dto.BrandAuthorizationResponse, 0, len(in))
	for _, a := range in {
		out = append(out, MapBrandAuthorization(a))
	}
	return out
}
