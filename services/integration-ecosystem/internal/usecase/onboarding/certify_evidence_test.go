package onboarding_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"zoikonex/integration-ecosystem/internal/domain/capability"
	dominv "zoikonex/integration-ecosystem/internal/domain/invocation"
	capabilityUC "zoikonex/integration-ecosystem/internal/usecase/capability"
)

func TestSandboxPassNeedsEvidence(t *testing.T) {
	ctx := context.Background()
	const conn, name = "conn-1", "nexus_device_sim"
	for _, tc := range []struct {
		label, note string
		record      *dominv.Record
		wantErr     error
		wantKey     string
	}{
		{label: "nothing on record", wantErr: capabilityUC.ErrTestEvidenceRequired},
		{label: "token note", note: "   ok      ", wantErr: capabilityUC.ErrTestEvidenceRequired},
		{label: "only a failed call", record: &dominv.Record{ConnectorID: conn, OperationName: name, Outcome: dominv.OutcomeProviderError}, wantErr: capabilityUC.ErrTestEvidenceRequired},
		{label: "another connector's success", record: &dominv.Record{ConnectorID: "conn-2", OperationName: name, Outcome: dominv.OutcomeSuccess}, wantErr: capabilityUC.ErrTestEvidenceRequired},
		{label: "another operation's success", record: &dominv.Record{ConnectorID: conn, OperationName: "other", Outcome: dominv.OutcomeSuccess}, wantErr: capabilityUC.ErrTestEvidenceRequired},
		{label: "successful call", record: &dominv.Record{InvocationID: "inv-9", ConnectorID: conn, OperationName: name, Outcome: dominv.OutcomeSuccess}, wantKey: "evidence_invocation_id"},
		{label: "written explanation", note: "Blocked in UAT; tested by MVNOC", wantKey: "evidence_note"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := newStack(t, "")
			s.operations.byID["op"] = &capability.Operation{OperationID: "op", ConnectorID: conn, TenantID: tenantID, OperationName: name, CertificationStatus: capability.CertUncertified}
			if tc.record != nil {
				s.invocations.records = append(s.invocations.records, *tc.record)
			}
			_, err := s.capabilityUC.Certify(ctx, "op", capability.CertSandboxPassed, approverID, tc.note)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				if len(s.outbox.events) != 0 {
					t.Error("a refused sign-off was recorded")
				}
				return
			}
			var ev map[string]string
			if err := json.Unmarshal([]byte(s.outbox.events[0].PayloadJSON), &ev); err != nil {
				t.Fatal(err)
			}
			if ev[tc.wantKey] == "" || ev["actor"] != approverID {
				t.Fatalf("evidence missing from the event: %v", ev)
			}
		})
	}
}
