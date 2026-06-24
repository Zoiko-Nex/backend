package http

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zoikonex/product-catalogue-commercial/internal/delivery/http/mapper"
	"zoikonex/product-catalogue-commercial/internal/domain/offer"
	"zoikonex/product-catalogue-commercial/internal/domain/pricerule"
	"zoikonex/product-catalogue-commercial/internal/domain/product"
)

func TestCatalogDenylist(t *testing.T) {
	// 1. Audit Product Redlining (Commercial Base)
	p := &product.Product{
		ProductID:        "p_123",
		TenantID:         "forbidden_tenant",
		BrandID:          "forbidden_brand",
		CountryCode:      "forbidden_country",
		CatalogVersionID: "forbidden_catalog_v",
		PolicyVersionID:  "forbidden_policy_v",
		TraceID:          "forbidden_trace",
		CorrelationID:    "forbidden_correlation",
		EvidenceID:       "forbidden_evidence",
		ProductName:      "Test Product",
		CreatedAt:        time.Now(),
	}

	productWire, _ := json.Marshal(mapper.MapToProductResponse(p))

	// 2. Audit Offer Redlining (Bundle Orchestration)
	o := &offer.Offer{
		OfferID:          "o_123",
		TenantID:         "forbidden_tenant",
		CatalogVersionID: "forbidden_catalog_v",
		TraceID:          "forbidden_trace",
		OfferName:        "Test Offer",
		CreatedAt:        time.Now(),
	}

	offerWire, _ := json.Marshal(mapper.MapToOfferResponse(o))

	// 3. Audit Price Rule Redlining (Financial Rules)
	pr := &pricerule.PriceRule{
		PriceRuleID:      "pr_123",
		TenantID:         "forbidden_tenant",
		RoundingPolicyID: "forbidden_rounding",
		TraceID:          "forbidden_trace",
		AmountMinorUnits: 1000,
		CreatedAt:        time.Now(),
	}

	ruleWire, _ := json.Marshal(mapper.MapToPriceRuleResponse(pr))

	// 4. Combine for Wire Scan
	auditWire := string(productWire) + string(offerWire) + string(ruleWire)

	// 5. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"country_code",
		"catalog_version_id",
		"policy_version_id",
		"trace_id",
		"correlation_id",
		"evidence_id",
		"rounding_policy_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Product Catalogue API wire: %s", field, auditWire)
		}
	}
}

func TestCatalogErrorResponseDenylist(t *testing.T) {
	// D2 uses respondError which should only expose code/message/retryable
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	respondError(recorder, req, 500, "TEST_ERROR", "test_message")
	
	auditWire := recorder.Body.String()
	
	denylist := []string{
		"tenant_id",
		"brand_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION: internal key '%s' leaked in error response: %s", field, auditWire)
		}
	}
}
