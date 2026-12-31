package providergateway

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// WithCredentialReadiness enables the credential-store part of
// SIMActivationReadiness. Without it the store is reported as not configured,
// which a production preflight treats as a failure.
func WithCredentialReadiness(checker domcred.ReadinessChecker) Option {
	return func(u *usecase) { u.readiness = checker }
}

// SIMActivationReadiness answers, for the calling tenant and brand, whether a
// verified retail SIM activation can be served (issue #230 deployment gate).
//
// Each step is reported on its own, so that a missing or misconfigured
// connector is never reported as a provider that does not support activation:
//
//  1. the connector an activation would use (same resolution as ActivateSIM);
//  2. the adapter registered for its provider;
//  3. whether that adapter activates SIMs and verifies expected codes, from
//     its declared, fixed property;
//  4. the credential store, by metadata and permission only.
//
// Read-only: nothing is built or sent, no Idempotency-Key is claimed, no
// invocation is recorded, and the credential's data is never read.
func (u *usecase) SIMActivationReadiness(ctx context.Context) (*pc.SIMActivationReadiness, error) {
	out := &pc.SIMActivationReadiness{
		Connector:       pc.ReadinessNotChecked,
		Adapter:         pc.ReadinessNotChecked,
		Activation:      pc.ReadinessNotChecked,
		CredentialStore: storeNotChecked(),
		ContractVersion: pc.ContractVersion,
	}
	capability, err := pc.CapabilityOf(pc.OpSIMActivate)
	if err != nil {
		return nil, err
	}

	conn, err := u.resolveConnector(ctx, capability, pc.OpSIMActivate)
	if err != nil {
		out.Connector = classifyConnectorError(err)
		u.logReadiness(ctx, out)
		return out, nil
	}
	out.Connector = pc.ReadinessConnectorOK
	out.Provider = conn.ProviderName

	// The credential store is checked whatever the adapter says, so a brand
	// declared excluded still reports it.
	if u.readiness == nil {
		out.CredentialStore = storeNotConfigured()
	} else {
		out.CredentialStore = u.readiness.CheckReadiness(ctx, conn.VaultCredentialPath)
	}

	adapter, err := u.registry.Lookup(capability, conn.ProviderName)
	if err != nil {
		out.Adapter = pc.ReadinessNoAdapter
		u.logReadiness(ctx, out)
		return out, nil
	}
	out.Adapter = pc.ReadinessAdapterOK
	if bound, ok := adapter.(pc.ConnectionBound); ok {
		adapter = bound.ForConnector(conn.ConnectorID)
	}
	out.Activation = activationCapability(adapter)

	out.Ready = out.Connector == pc.ReadinessConnectorOK &&
		out.Adapter == pc.ReadinessAdapterOK &&
		out.Activation == pc.ActivationSupported &&
		out.CredentialStore.Ready()
	u.logReadiness(ctx, out)
	return out, nil
}

// activationCapability classifies what an adapter declares. Anything that is
// not an explicit, known declaration is CODE_VERIFICATION_UNDECLARED, which no
// exclusion can cover.
func activationCapability(adapter pc.Adapter) string {
	if !pc.Supports(adapter, pc.OpSIMActivate) {
		return pc.ActivationUnsupported
	}
	if _, ok := adapter.(pc.SIMActivationResolver); !ok {
		return pc.ActivationCodeVerificationUnsupported
	}
	v, ok := adapter.(pc.ExpectedCodeVerifier)
	if !ok {
		return pc.ActivationVerificationUndeclared
	}
	switch d := v.ExpectedCodeVerification(); d {
	case pc.ActivationSupported, pc.ActivationBillingCodeUnverifiable:
		return d
	default:
		return pc.ActivationVerificationUndeclared
	}
}

// classifyConnectorError maps resolveConnector's refusals onto readiness
// results. resolveConnector reports them as canonical errors whose message
// begins with the sentinel's text.
func classifyConnectorError(err error) string {
	var canonical *pc.Error
	if errors.As(err, &canonical) {
		switch {
		case strings.HasPrefix(canonical.Message, ErrNoConnector.Error()):
			return pc.ReadinessNoConnector
		case strings.HasPrefix(canonical.Message, ErrAmbiguousProvider.Error()):
			return pc.ReadinessAmbiguousConnector
		}
	}
	return pc.ReadinessConnectorError
}

func storeNotChecked() domcred.StoreReadiness {
	nc := domcred.StoreCheck{Status: domcred.CheckNotChecked}
	return domcred.StoreReadiness{Token: nc, Permission: nc, Secret: nc}
}

func storeNotConfigured() domcred.StoreReadiness {
	f := domcred.StoreCheck{Status: domcred.CheckFailed, Reason: domcred.ReasonStoreNotConfigured}
	return domcred.StoreReadiness{Token: f, Permission: f, Secret: f}
}

// logReadiness records the outcome. Statuses and identifiers only: no
// credential, path or provider value.
func (u *usecase) logReadiness(ctx context.Context, r *pc.SIMActivationReadiness) {
	if u.logger == nil {
		return
	}
	u.logger.InfoContext(ctx, "sim activation readiness checked",
		slog.String("tenant_id", tenantFrom(ctx)),
		slog.String("brand_id", callerBrand(ctx)),
		slog.Bool("ready", r.Ready),
		slog.String("connector", r.Connector),
		slog.String("adapter", r.Adapter),
		slog.String("activation", r.Activation),
		slog.String("provider", r.Provider),
		slog.String("credential_token", r.CredentialStore.Token.Status),
		slog.String("credential_permission", r.CredentialStore.Permission.Status),
		slog.String("credential_secret", r.CredentialStore.Secret.Status))
}
