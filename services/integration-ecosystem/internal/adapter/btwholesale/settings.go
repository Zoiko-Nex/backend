package btwholesale

import (
	"context"
	"fmt"
	"strings"

	dommap "zoikonex/integration-ecosystem/internal/domain/mapping"
	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// BT identifiers come from the connector's registered mappings (INT-ARC-012),
// never from code. Two kinds of entry:
//
// Translations of canonical values:
//
//	PLAN          product_offering_ref  → BT product offering id
//	PLAN          product_family_ref    → BT offering family (qualification)
//	FEATURE       add_on_offering_refs  → BT add-on offering id
//	BILLING_CODE  billing_reference     → BT billing account id
//
// Connector settings, held as BILLING_CODE entries under reserved canonical
// keys (the bt. prefix, which a billing_reference may not use):
//
//	bt.cug_id                              → CUG id (relatedParty role BtCug)
//	bt.reseller_id                         → ATT_RT_ResellerID
//	bt.appointment_product_family          → productFamily header (APIs 6, 7)
//	bt.appointment_product_specification   → productSpecification.id (APIs 6, 7)
//	bt.install_type.new                    → ATT_RT_InstallType for line_type NEW
//	bt.install_type.existing               → ATT_RT_InstallType for line_type EXISTING
//
// Settings live in the mapping registry rather than a new connector column
// because they need the same governance: versioned, registered by someone
// other than their author, and scoped to one connector of one tenant. A CUG
// decides which BT account an order is placed and billed against.
const (
	settingPrefix                   = "bt."
	settingCUG                      = "bt.cug_id"
	settingResellerID               = "bt.reseller_id"
	settingAppointmentProductFamily = "bt.appointment_product_family"
	settingAppointmentProductSpec   = "bt.appointment_product_specification"
	settingInstallTypePrefix        = "bt.install_type."
)

// resolve looks up a mapping. Every failure refuses the call before dispatch,
// naming the kind and key but not any value.
func (a *Adapter) resolve(ctx context.Context, kind dommap.Kind, canonical, what string) (string, error) {
	if a.mappings == nil {
		return "", pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("no mapping registry is configured, so %s cannot be resolved for BT Wholesale (INT-ARC-012)", what), "", "")
	}
	v, err := a.mappings.ResolveForward(ctx, a.connectorID, kind, canonical)
	v = strings.TrimSpace(v)
	if err != nil || v == "" {
		return "", pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("%s is not configured: register a %s mapping for %q on this connector (INT-ARC-012); nothing was sent", what, kind, canonical), "", "")
	}
	if strings.ContainsAny(v, "\r\n") {
		return "", pc.NewError(pc.ErrCodeUnsupported,
			fmt.Sprintf("the %s mapping for %q contains a line break; nothing was sent", kind, canonical), "", "")
	}
	return v, nil
}

func (a *Adapter) setting(ctx context.Context, key, what string) (string, error) {
	return a.resolve(ctx, dommap.KindBillingCode, key, what)
}

// translation resolves a caller-supplied canonical value. A value in the
// reserved settings namespace is refused, so a caller cannot ask for the CUG
// by naming it as a billing reference.
func (a *Adapter) translation(ctx context.Context, kind dommap.Kind, canonical, what string) (string, error) {
	canonical = strings.TrimSpace(canonical)
	if canonical == "" {
		return "", pc.NewError(pc.ErrCodeInvalidRequest, what+" is required by BT Wholesale", "", "")
	}
	if strings.HasPrefix(strings.ToLower(canonical), settingPrefix) {
		return "", pc.NewError(pc.ErrCodeInvalidRequest,
			fmt.Sprintf("%s must not start with %q: that prefix is reserved for connector settings", what, settingPrefix), "", "")
	}
	return a.resolve(ctx, kind, canonical, what)
}
