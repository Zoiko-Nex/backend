package mapper

import (
	"zoikonex/integration-ecosystem/internal/delivery/http/dto"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
	providergatewayUC "zoikonex/integration-ecosystem/internal/usecase/providergateway"
)

// MapSIMActivationAccepted maps the activation write's answer. ok is false when
// the result carries no provisioning result.
func MapSIMActivationAccepted(r *providergatewayUC.Result) (dto.SIMActivationAccepted, bool) {
	if r == nil {
		return dto.SIMActivationAccepted{}, false
	}
	resp, ok := r.Response.(*pc.ProvisioningResult)
	if !ok || resp == nil {
		return dto.SIMActivationAccepted{}, false
	}
	return dto.SIMActivationAccepted{
		Response: dto.SIMActivationAcceptedResult{
			Subscriber: dto.SubscriberRefResponse{
				MSISDNLast4: Last4(resp.AllocatedMSISDN),
				ICCIDLast4:  Last4(resp.Subscriber.ICCID),
			},
			// Never confirmed here, whatever the gateway returned.
			State:             string(pc.ServicePending),
			Confirmed:         false,
			ProviderReference: invocationUC.MaskIdentifiers(resp.ProviderReference),
		},
		ProviderCallMeta: meta(r),
		Replayed:         r.Replayed,
	}, true
}

// MapSIMActivationStatus maps the activation status. The MSISDN passes only on
// CONFIRMED.
func MapSIMActivationStatus(s *pc.ActivationStatus) dto.SIMActivationStatusResponse {
	if s == nil {
		return dto.SIMActivationStatusResponse{Status: string(pc.ActivationOutcomeUnknown)}
	}
	out := dto.SIMActivationStatusResponse{
		Status:                string(s.Status),
		SubscriberState:       string(s.SubscriberState),
		ProviderTransactionID: s.ProviderTransactionID,
		ProviderResultCode:    s.ProviderResultCode,
		InvocationID:          s.InvocationID,
		UAT:                   s.UAT,
		Detail:                invocationUC.MaskIdentifiers(s.Detail),
	}
	if s.Status == pc.ActivationConfirmed {
		out.ConfirmedBy = s.ConfirmedBy
		out.MSISDN = s.MSISDN
	}
	return out
}
