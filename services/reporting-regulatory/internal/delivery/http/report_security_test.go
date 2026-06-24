package http

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zoikonex/reporting-regulatory/internal/delivery/http/mapper"
	"zoikonex/reporting-regulatory/internal/domain/export"
)

func TestReportDenylist(t *testing.T) {
	// 1. Audit Export Redlining (Regulatory Metadata)
	e := &export.RegulatoryExport{
		ExportID:            "exp_123",
		TenantID:            "forbidden_tenant",
		BrandID:             "forbidden_brand",
		DataResidencyRegion: "forbidden_region",
		StorageRef:          "forbidden_bucket_path",
		SigningKeyID:        "forbidden_key_id",
		Signature:           "forbidden_sig",
		EvidenceID:          "forbidden_evidence",
		PolicyVersionID:     "forbidden_policy",
		CorrelationID:       "forbidden_correlation",
		CreatedAt:           time.Now(),
	}

	exportWire, _ := json.Marshal(mapper.MapToExportResponse(e))

	// 2. Combined scan logic
	auditWire := string(exportWire)

	// 3. Mandatory ZN-ADR-018 Denylist Audit
	denylist := []string{
		"forbidden",
		"tenant_id",
		"brand_id",
		"data_residency_region",
		"storage_ref",
		"signing_key_id",
		"signature",
		"evidence_id",
		"policy_version_id",
		"correlation_id",
	}

	for _, field := range denylist {
		if strings.Contains(auditWire, field) {
			t.Errorf("SECURITY VIOLATION (ZN-ADR-018): internal field '%s' detected in public Reporting API wire: %s", field, auditWire)
		}
	}
}
