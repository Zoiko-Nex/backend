package holders

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/zoiko/zoikonex/packages/platform/serviceclient"

	"zoikonex/customer-account/internal/domain/record"
)

func customerRecord(customerID string) string {
	return "/v1/customer-records/" + url.PathEscape(customerID)
}

func (c Client) Line(ctx context.Context, tenantID, customerID, simID string) (*record.LineFacts, error) {
	var l record.LineFacts
	err := c.Orders.Do(ctx, http.MethodGet, tenantID, customerRecord(customerID)+"/lines/"+url.PathEscape(simID), nil, &l)
	return &l, lineError(err)
}

func (c Client) LineUsage(ctx context.Context, tenantID, customerID, simID string) (*record.LineUsage, error) {
	var u record.LineUsage
	err := c.Carrier.Do(ctx, http.MethodGet, tenantID, customerRecord(customerID)+"/lines/"+url.PathEscape(simID)+"/usage", nil, &u)
	return &u, lineError(err)
}

func (c Client) ESIMCode(ctx context.Context, tenantID, customerID, simID string, check *record.Check, actor string) (*record.ESIMCode, error) {
	var code record.ESIMCode
	err := lineError(c.Carrier.Do(ctx, http.MethodPost, tenantID, customerRecord(customerID)+"/lines/"+url.PathEscape(simID)+"/esim-code",
		map[string]string{"check_id": check.ID, "check_method": check.Method, "actor": actor}, &code))
	if errors.Is(err, record.ErrUsage) { // the same refusal, about another read
		err = record.ErrCode
	}
	return &code, err
}

func (c Client) LinePlan(ctx context.Context, tenantID, customerID string, references []string, productID, priceRuleID string) (*record.LinePlan, error) {
	var p record.LinePlan
	err := c.Billing.Do(ctx, http.MethodPost, tenantID, "/v1/line-plans", map[string]any{"customer_id": customerID,
		"line_references": references, "product_id": productID, "price_rule_id": priceRuleID}, &p)
	return &p, lineError(err)
}

func (c Client) ChangeLine(ctx context.Context, tenantID, customerID string, r record.LineRequest) error {
	// What the customer was told is checked here, and means nothing to ordering.
	r.ToldMonthly, r.ToldCurrency = 0, ""
	return lineError(c.Orders.Do(ctx, http.MethodPost, tenantID, customerRecord(customerID)+"/line-actions", r, nil))
}

func (c Client) CloseLineAction(ctx context.Context, tenantID, customerID, actionID, reason, actor string) error {
	return lineError(c.Orders.Do(ctx, http.MethodPost, tenantID, customerRecord(customerID)+"/line-actions/"+url.PathEscape(actionID)+"/close",
		map[string]string{"reason": reason, "actor": actor}, nil))
}

// lineProblems says in plain words why ordering or billing refused.
var lineProblems = map[string]error{
	"NOT_FOUND":                record.ErrNoLine,
	"LINE_ACTION_OPEN":         fmt.Errorf("%w: another change to this line is not finished", record.ErrLineChange),
	"LINE_ACTION_NOT_POSSIBLE": fmt.Errorf("%w: the line's status or plan does not allow it", record.ErrLineChange),
	"SIM_NOT_AVAILABLE":        fmt.Errorf("%w: this SIM is not in stock, or not checked with the carrier yet", record.ErrLineChange),
	"NO_SIM_AVAILABLE":         fmt.Errorf("%w: no eSIM is left in stock", record.ErrLineChange),
	"PLAN_MAPPING_INVALID":     fmt.Errorf("%w: this plan is not linked to a carrier plan yet", record.ErrLineChange),
	"PRICE_UNUSABLE":           fmt.Errorf("%w: this plan has no monthly price that can be charged", record.ErrLineChange),
	"CONFLICT":                 fmt.Errorf("%w: billing has more than one running plan for this line. End the wrong one in Billing first", record.ErrLineChange),
	"EVIDENCE_UNAVAILABLE":     record.ErrLineEvidence,
	"SHIPMENT_NOT_POSSIBLE":    fmt.Errorf("%w: this parcel was already asked for", record.ErrLineChange),
	"NO_USAGE":                 fmt.Errorf("%w: the line is not in service, so the carrier counts nothing on it", record.ErrLineChange),
	"NO_ESIM":                  fmt.Errorf("%w: the line has no eSIM in service", record.ErrLineChange),
	"CARRIER_UNAVAILABLE":      record.ErrUsage,
}

func lineError(err error) error {
	if err == nil {
		return nil
	}
	var se *serviceclient.StatusError
	if errors.As(err, &se) {
		if known := lineProblems[se.Code]; known != nil {
			return known
		}
		if se.Status == http.StatusBadRequest {
			return fmt.Errorf("%w: the change was not accepted; check the SIM number and the plan", record.ErrInvalid)
		}
	}
	return fmt.Errorf("%w: %v", record.ErrLineService, err)
}
