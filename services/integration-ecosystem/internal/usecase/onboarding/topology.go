package onboarding

import (
	"context"
	"errors"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	dom "zoikonex/integration-ecosystem/internal/domain/onboarding"
)

var (
	// ErrTopologyLocked refuses a change once the connector is certified or live:
	// the approver set and the approvals were decided from the old values.
	ErrTopologyLocked = errors.New("commercial details can only be changed before go-live (DRAFT, CONTRACTED or SANDBOX)")
	// ErrTopologyUnderApproval refuses a change while approvers are deciding on it.
	ErrTopologyUnderApproval = errors.New("a go-live request is open; withdraw it before changing the commercial details it was opened with")
	// ErrTopologyUnchanged is a request that would change nothing.
	ErrTopologyUnchanged = errors.New("no commercial detail was changed")
)

// Topology is the ED-2026-08 §4.1 commercial and regulatory attributes. An
// empty field keeps the stored value, so nothing is cleared by omission.
type Topology struct {
	TenancyMode         string `json:"tenancy_mode"`
	ContractingEntity   string `json:"contracting_entity"`
	CredentialScope     string `json:"credential_scope"`
	FundsFlowMode       string `json:"funds_flow_mode"`
	MerchantOrPayeeRole string `json:"merchant_or_payee_role"`
	RegulatedRole       string `json:"regulated_role"`
	DataProcessingRole  string `json:"data_processing_role"`
	RevenuePresentation string `json:"revenue_presentation"`
	ArrangementVersion  string `json:"arrangement_version"`
}

func topologyOf(c *connector.Connector) map[string]string {
	return map[string]string{
		"tenancy_mode": c.TenancyMode, "contracting_entity": c.ContractingEntity,
		"credential_scope": c.CredentialScope, "funds_flow_mode": c.FundsFlowMode,
		"merchant_or_payee_role": c.MerchantOrPayeeRole, "regulated_role": c.RegulatedRole,
		"data_processing_role": c.DataProcessingRole, "revenue_presentation": c.RevenuePresentation,
		"arrangement_version": c.ArrangementVersion,
	}
}

// DeclareTopology sets the commercial details of a connector that is not live.
//
// The second pair of eyes is the go-live approval itself: the details are fixed
// from the moment a PRODUCTION request opens, so what the approvers decide on is
// what goes live. Who changed what, from and to, is recorded with the change.
func (u *usecase) DeclareTopology(ctx context.Context, connectorID string, t Topology, actor string) (*connector.Connector, error) {
	var out *connector.Connector
	err := u.txManager.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.connectors.GetByID(ctx, connectorID)
		if err != nil {
			return err
		}
		if c == nil {
			return ErrConnectorNotFound
		}
		switch c.Status {
		case connector.StatusDraft, connector.StatusContracted, connector.StatusSandbox:
		default:
			return ErrTopologyLocked
		}
		acts, err := u.activations.ListByConnector(ctx, connectorID)
		if err != nil {
			return err
		}
		for _, a := range acts {
			open := a.State == dom.ActDraft || a.State == dom.ActQualified || a.State == dom.ActApproved
			if a.Environment == dom.EnvProduction && open {
				return ErrTopologyUnderApproval
			}
		}

		before := topologyOf(c)
		if err := c.ApplyTopology(t.TenancyMode, t.ContractingEntity, t.CredentialScope, t.FundsFlowMode,
			t.MerchantOrPayeeRole, t.RegulatedRole, t.DataProcessingRole, t.RevenuePresentation, t.ArrangementVersion); err != nil {
			return err
		}
		fields := map[string]string{}
		for k, now := range topologyOf(c) {
			if now != before[k] {
				fields[k+"_from"], fields[k+"_to"] = before[k], now
			}
		}
		if len(fields) == 0 {
			return ErrTopologyUnchanged
		}
		fields["connector_id"], fields["tenant_id"], fields["changed_by"] = c.ConnectorID, c.TenantID, actor
		if err := u.connectors.Update(ctx, c); err != nil {
			return err
		}
		out = c
		return u.emit(ctx, "ConnectorCommercialDetailsDeclared", c.ConnectorID, fields)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
