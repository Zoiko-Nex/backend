package ieclient

import (
	"context"

	"zoikonex/order-management-provisioning/internal/domain/lineaction"
	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
)

// changes maps our kinds of change to the gateway's.
var changes = map[string]string{lineaction.Suspend: "SUSPEND", lineaction.Resume: "RESTORE", lineaction.TurnOff: "TERMINATE",
	lineaction.ChangeSIM: "CHANGE_SIM", lineaction.ChangePlan: "CHANGE_PLAN", lineaction.ChangeNumber: "CHANGE_NUMBER"}

// lineChange is one change, sent under the action's own id.
func lineChange(a *lineaction.Action) map[string]any {
	body := map[string]any{"change": changes[a.Kind], "subscriber": map[string]string{"msisdn": a.MSISDN, "iccid": a.ICCID}, "idempotency_key": a.ID}
	if a.NewICCID != "" {
		body["new_iccid"] = a.NewICCID
	}
	if a.PlanReference != "" {
		body["plan_reference"] = a.PlanReference
	}
	if a.PostalCode != "" {
		body["postal_code"] = a.PostalCode
	}
	return body
}

// ChangeLine sends the change once. Its answer is acceptance only.
func (c *Client) ChangeLine(ctx context.Context, a *lineaction.Action) (string, error) {
	var out struct {
		Response struct {
			ProviderReference string `json:"provider_reference"`
		} `json:"response"`
	}
	body := lineChange(a)
	body["reason"] = a.Reason
	err := c.post(ctx, a.TenantID, a.BrandID, "/v1/providers/provisioning/subscribers/change", a.ID, a.CorrelationID, body, &out)
	return out.Response.ProviderReference, err
}

// LineChangeStatus reads what became of the change.
func (c *Client) LineChangeStatus(ctx context.Context, a *lineaction.Action) (*activationUC.ProviderStatus, error) {
	return c.status(ctx, a.TenantID, a.BrandID, "/v1/providers/provisioning/subscribers/change-status", lineChange(a))
}
