package ieclient

import (
	"context"
	"errors"
	"fmt"

	activationUC "zoikonex/order-management-provisioning/internal/usecase/activation"
	"zoikonex/order-management-provisioning/internal/usecase/lineadoption"
)

const notFoundAtCarrier = "RESOURCE_NOT_FOUND"

// ReadLine reads the carrier's record of a line by its ICCID. It changes
// nothing there.
func (c *Client) ReadLine(ctx context.Context, tenantID, brandID, iccid string) (*lineadoption.CarrierLine, error) {
	var out struct {
		Response struct {
			Subscriber struct {
				MSISDNLast4 string `json:"msisdn_last4"`
				ICCIDLast4  string `json:"iccid_last4"`
			} `json:"subscriber"`
			State         string `json:"state"`
			PlanReference string `json:"plan_reference"`
		} `json:"response"`
	}
	err := c.post(ctx, tenantID, brandID, "/v1/providers/provisioning/subscribers/lookup", "", "", map[string]any{"subscriber": subscriberRef{ICCID: iccid}}, &out)
	if activationUC.GatewayCode(err) == notFoundAtCarrier {
		return &lineadoption.CarrierLine{NotFound: true}, nil
	}
	if err != nil {
		var refusal *activationUC.GatewayError
		if errors.As(err, &refusal) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", activationUC.ErrGatewayUnavailable, err)
	}
	r := out.Response
	if r.State == "" || len(iccid) < 4 || r.Subscriber.ICCIDLast4 != iccid[len(iccid)-4:] {
		return nil, fmt.Errorf("%w: the answer is about another SIM", activationUC.ErrGatewayUnavailable)
	}
	return &lineadoption.CarrierLine{State: r.State, MSISDNLast4: r.Subscriber.MSISDNLast4, PlanReference: r.PlanReference}, nil
}
