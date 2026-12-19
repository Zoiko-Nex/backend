package nexus

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// Subscriber usage (POST /subscriber/usage), MVNO-C business flows section 6.
// Shape confirmed on a live DriverX line (2026-12-18): result.baseProduct.product[],
// each with a productId and usage[] entries holding limit (category, type,
// bucketValue, bucketValueUnit), used, unit, remaining, remainingUnit and
// currentBehavior; amounts are decimal strings.

const opSubscriberUsage = "nexus_subscriber_usage"

func (a *Adapter) buildSubscriberUsage(canonical any) (*pc.ProviderCall, error) {
	req, err := cast[*pc.SubscriberUsageRequest](canonical)
	if err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	// Nexus answers 106 unless both are given.
	if req.Subscriber.MSISDN == "" || req.Subscriber.ICCID == "" {
		return nil, pc.NewError(pc.ErrCodeInvalidRequest, "a Nexus usage read needs both msisdn and iccid", "", "")
	}
	return jsonCall(opSubscriberUsage, "", subscriberKey(req.Subscriber))
}

type nexusUsageBody struct {
	Result struct {
		MSISDN      string `json:"msisdn"`
		ICCID       string `json:"iccid"`
		BaseProduct struct {
			Product []struct {
				ProductID      string `json:"productId"`
				ExpiryDateTime string `json:"expiryDateTime"`
				RenewalInfo    struct {
					AutoRenew bool `json:"autoRenew"`
				} `json:"renewalInfo"`
				Usage []struct {
					Limit struct {
						Category        string `json:"category"`
						Type            string `json:"type"`
						BucketValue     string `json:"bucketValue"`
						BucketValueUnit string `json:"bucketValueUnit"`
					} `json:"limit"`
					Used            string `json:"used"`
					Unit            string `json:"unit"`
					Remaining       string `json:"remaining"`
					RemainingUnit   string `json:"remainingUnit"`
					CurrentBehavior string `json:"currentBehavior"`
				} `json:"usage"`
			} `json:"product"`
		} `json:"baseProduct"`
	} `json:"result"`
}

var nexusUsageCategories = map[string]string{"DATA": pc.UsageData, "VOICE": pc.UsageVoice, "MESSAGE": pc.UsageSMS}

var nexusUsageScopes = map[string]string{
	"HOME":         pc.ScopeHome,
	"HOME-DOMROAM": pc.ScopeHomeAndDomesticRoam,
	"INTLROAM":     pc.ScopeInternationalRoaming,
}

var decimalAmount = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// quantity keeps an exact decimal amount in a canonical unit. An amount or unit
// it cannot read is left empty or UNMAPPED, never guessed.
func quantity(amount, unit string) pc.Quantity {
	amount, unit = strings.TrimSpace(amount), strings.ToUpper(strings.TrimSpace(unit))
	if !decimalAmount.MatchString(amount) {
		amount = ""
	}
	if !pc.ValidUsageUnit(unit) {
		unit = pc.ScopeUnmapped
	}
	return pc.Quantity{Amount: amount, Unit: unit}
}

func (a *Adapter) parseUsage(body []byte, now time.Time) (any, error) {
	var raw nexusUsageBody
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, pc.NewError(pc.ErrCodeUnmapped, "usage answer was not readable", "", "")
	}
	resp := &pc.SubscriberUsageResponse{
		Subscriber: pc.SubscriberRef{MSISDN: raw.Result.MSISDN, ICCID: raw.Result.ICCID},
		Buckets:    []pc.UsageBucket{},
		ReadAt:     now.UTC(),
	}
	for _, p := range raw.Result.BaseProduct.Product {
		var expires *time.Time
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(p.ExpiryDateTime)); err == nil {
			utc := t.UTC()
			expires = &utc
		}
		for _, u := range p.Usage {
			category, ok := nexusUsageCategories[strings.ToUpper(strings.TrimSpace(u.Limit.Category))]
			if !ok {
				category = pc.ScopeUnmapped
			}
			scope, ok := nexusUsageScopes[strings.ToUpper(strings.TrimSpace(u.Limit.Type))]
			if !ok {
				scope = pc.ScopeUnmapped
			}
			resp.Buckets = append(resp.Buckets, pc.UsageBucket{
				Category:  category,
				Scope:     scope,
				Limit:     quantity(u.Limit.BucketValue, u.Limit.BucketValueUnit),
				Used:      quantity(u.Used, u.Unit),
				Remaining: quantity(u.Remaining, u.RemainingUnit),
				// Only an explicit BLOCKED counts; "Active" and anything else
				// does not stop use.
				Blocked:           strings.EqualFold(strings.TrimSpace(u.CurrentBehavior), "BLOCKED"),
				AutoRenew:         p.RenewalInfo.AutoRenew,
				ExpiresAt:         expires,
				ProviderReference: p.ProductID,
			})
		}
	}
	return resp, nil
}
