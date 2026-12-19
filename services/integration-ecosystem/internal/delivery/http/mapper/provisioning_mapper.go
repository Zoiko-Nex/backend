package mapper

import (
	"strings"

	"zoikonex/integration-ecosystem/internal/delivery/http/dto"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// Static mappers for the canonical provisioning reads (ZN-ADR-018). Full MSISDN,
// ICCID and IMEI values never reach a DTO.

// MapSubscriberLookup maps a gateway result. ok is false when the result does not
// carry a subscriber response, which the handler reports as a gateway defect.
// MapSubscriberUsage maps a usage read; false when the gateway returned no
// usage response.
func MapSubscriberUsage(r *providergatewayUC.Result) (dto.SubscriberUsageResponse, bool) {
	if r == nil {
		return dto.SubscriberUsageResponse{}, false
	}
	resp, ok := r.Response.(*pc.SubscriberUsageResponse)
	if !ok || resp == nil {
		return dto.SubscriberUsageResponse{}, false
	}
	return dto.SubscriberUsageResponse{
		Response: dto.SubscriberUsageResult{
			Subscriber: dto.SubscriberRefResponse{MSISDNLast4: Last4(resp.Subscriber.MSISDN), ICCIDLast4: Last4(resp.Subscriber.ICCID)},
			Buckets:    usageBuckets(resp.Buckets),
			ReadAt:     resp.ReadAt,
		},
		ProviderCallMeta: meta(r),
	}, true
}

func usageBuckets(in []pc.UsageBucket) []dto.UsageBucketResponse {
	q := func(v pc.Quantity) dto.UsageQuantity { return dto.UsageQuantity{Amount: v.Amount, Unit: v.Unit} }
	out := make([]dto.UsageBucketResponse, 0, len(in))
	for _, b := range in {
		out = append(out, dto.UsageBucketResponse{Category: b.Category, Scope: b.Scope, Limit: q(b.Limit), Used: q(b.Used),
			Remaining: q(b.Remaining), Blocked: b.Blocked, AutoRenew: b.AutoRenew, ExpiresAt: b.ExpiresAt,
			ProviderReference: b.ProviderReference})
	}
	return out
}

func MapSubscriberLookup(r *providergatewayUC.Result) (dto.SubscriberLookupResponse, bool) {
	if r == nil {
		return dto.SubscriberLookupResponse{}, false
	}
	resp, ok := r.Response.(*pc.SubscriberGetResponse)
	if !ok || resp == nil {
		return dto.SubscriberLookupResponse{}, false
	}
	out := dto.SubscriberLookupResponse{
		Response: dto.SubscriberLookupResult{
			Subscriber: dto.SubscriberRefResponse{
				MSISDNLast4: Last4(resp.Subscriber.MSISDN),
				ICCIDLast4:  Last4(resp.Subscriber.ICCID),
			},
			State:             string(stateOrUnknown(resp.State)),
			PlanReference:     resp.PlanReference,
			Features:          resp.Features,
			ProviderReference: invocationUC.MaskIdentifiers(resp.ProviderReference),
		},
		ProviderCallMeta: meta(r),
	}
	if resp.Device != nil {
		d := mapDevice(*resp.Device)
		out.Response.Device = &d
	}
	return out, true
}

// MapDeviceLookup maps a gateway result carrying device information.
func MapDeviceLookup(r *providergatewayUC.Result) (dto.DeviceLookupResponse, bool) {
	if r == nil {
		return dto.DeviceLookupResponse{}, false
	}
	info, ok := r.Response.(*pc.DeviceInfo)
	if !ok || info == nil {
		return dto.DeviceLookupResponse{}, false
	}
	return dto.DeviceLookupResponse{Response: mapDevice(*info), ProviderCallMeta: meta(r)}, true
}

func mapDevice(d pc.DeviceInfo) dto.DeviceLookupResult {
	return dto.DeviceLookupResult{
		IMEILast4:          Last4(d.IMEI),
		TAC:                d.TAC,
		Manufacturer:       d.Manufacturer,
		Model:              d.Model,
		NetworkCompatible:  string(capableOrUnknown(d.NetworkCompatible)),
		VoLTECapable:       string(capableOrUnknown(d.VoLTECapable)),
		WiFiCallingCapable: string(capableOrUnknown(d.WiFiCallingCapable)),
		ESIMCapable:        string(capableOrUnknown(d.ESIMCapable)),
		FiveGCapable:       string(capableOrUnknown(d.FiveGCapable)),
	}
}

func meta(r *providergatewayUC.Result) dto.ProviderCallMeta {
	return dto.ProviderCallMeta{
		Provider: r.Provider, ProviderAPIVersion: r.ProviderAPIVersion, ContractVersion: r.ContractVersion,
		InvocationID: r.InvocationID, Attempts: r.Attempts, DurationMs: r.DurationMs, UAT: r.UAT,
	}
}

// stateOrUnknown is the last line of defence for the UNKNOWN-never-ACTIVE rule
// on the wire: only a definite canonical state passes; anything else, including
// an empty one, is UNKNOWN.
func stateOrUnknown(s pc.ServiceState) pc.ServiceState {
	switch s {
	case pc.ServiceActive, pc.ServiceSuspended, pc.ServiceDeactivated, pc.ServicePending:
		return s
	default:
		return pc.ServiceUnknown
	}
}

func capableOrUnknown(c pc.Capable) pc.Capable {
	switch c {
	case pc.CapableYes, pc.CapableNo:
		return c
	default:
		return pc.CapableUnknown
	}
}

// Last4 returns the last four characters of an identifier, or "" for none.
func Last4(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}
