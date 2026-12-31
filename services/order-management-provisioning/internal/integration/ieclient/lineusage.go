package ieclient

import (
	"context"
	"fmt"

	dom "zoikonex/order-management-provisioning/internal/domain/lineaction"
)

// LineUsage reads what the carrier counts on a line now. It changes nothing
// there and nothing is kept.
func (c *Client) LineUsage(ctx context.Context, l *dom.Line) (*dom.Usage, error) {
	var out struct {
		Response struct {
			Subscriber struct {
				ICCIDLast4 string `json:"iccid_last4"`
			} `json:"subscriber"`
			dom.Usage
		} `json:"response"`
	}
	err := c.post(ctx, l.TenantID, l.BrandID, "/v1/providers/provisioning/subscribers/usage", "", "",
		map[string]any{"subscriber": map[string]string{"msisdn": l.MSISDN, "iccid": l.ICCID}}, &out)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", dom.ErrUsageUnread, err)
	}
	r := out.Response
	if r.ReadAt.IsZero() || len(l.ICCID) < 4 || r.Subscriber.ICCIDLast4 != l.ICCID[len(l.ICCID)-4:] {
		return nil, fmt.Errorf("%w: the answer is about another SIM or has no time", dom.ErrUsageUnread)
	}
	return &r.Usage, nil
}
