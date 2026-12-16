package transatel

import (
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The capability matrix this adapter ships: every Transatel call ZoikoNex
// makes, from the public specs (connectivity-management subscribers 1.43, SIM
// management sims 1.17). Transatel serves each API under its own prefix on one
// host, so the connector's base_url is https://api.transatel.com and every path
// carries its API prefix. Seeding registers them all UNCERTIFIED
// (POST /v1/connectors/{id}/operations/seed).
//
// Left out on purpose:
//   - cancelling a PAC or STAC: the code is in the URL path, where any proxy
//     or access log would keep it;
//   - early termination fees: a commercial and regulatory decision, not yet
//     made;
//   - reserving an eSIM from inventory: it names no subscriber, so it cannot
//     be confined to test SIMs.

const (
	subscribersAPI = "/connectivity-management/subscribers"
	simsAPI        = "/sim-management/sims"
	webhooksAPI    = "/webhooks"
)

const (
	opTransactionGet           = "transatel_transaction_get"
	opSubscriberSIMSwapByICCID = "transatel_subscriber_sim_swap_by_iccid"
	opSubscriberNumberSwap     = "transatel_subscriber_msisdn_swap_by_iccid"
	opSubscriberModifyByICCID  = "transatel_subscriber_modify_by_iccid"
)

const (
	opUKPortInfo       = "transatel_uk_portability_get"
	opUKPortInRequest  = "transatel_uk_port_in_request_by_iccid"
	opUKPortDateChange = "transatel_uk_port_date_change_by_iccid"
	opUKPortCancel     = "transatel_uk_port_cancel_by_iccid"
	opUKCodeRequest    = "transatel_uk_switch_code_request_by_iccid"
	opESIMGet          = "transatel_esim_get_by_iccid"
	opESIMRelease      = "transatel_esim_release_by_iccid"

	opWebhookList   = "transatel_webhook_list"
	opWebhookCreate = "transatel_webhook_create"
	opWebhookUpdate = "transatel_webhook_update"
	opWebhookTest   = "transatel_webhook_send_test_event"
)

// CatalogEntry is one Transatel call.
//
// Secret marks a call whose answer carries a credential (a PAC or STAC, an
// eSIM activation code): it goes back to the caller once and is never stored.
type CatalogEntry struct {
	Name   string
	Method string
	Path   string
	// Mutates: the call can change the line at Transatel. Every write is
	// never retried: the spec promises no deduplication.
	Mutates bool
	// Irreversible: Transatel cannot undo it (terminate, SIM swap).
	Irreversible bool
	// CanonicalOp is the canonical operation the adapter maps onto it, if any.
	// The others are invoked directly (test SIMs in UAT, the console).
	CanonicalOp pc.Operation
	Secret      bool
	// AccountLevel: the call configures the account (its webhooks), not a
	// line, so it names no subscriber. In UAT it is allowed without one; it
	// cannot touch a customer's line.
	AccountLevel bool
	Description  string
}

// Effect is the entry's effect class, the vocabulary rate policies use.
func (e CatalogEntry) Effect() string {
	switch {
	case !e.Mutates:
		return "READ"
	case e.Irreversible:
		return "MUTATE_IRREVERSIBLE"
	default:
		return "MUTATE_REVERSIBLE"
	}
}

var catalog = []CatalogEntry{
	{Name: opSubscriberGetByICCID, Method: "GET", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}",
		CanonicalOp: pc.OpSubscriberGet,
		Description: "Subscriber details by SIM serial: status, number, rate plan. Read."},
	{Name: opSubscriberGetByMSISDN, Method: "GET", Path: subscribersAPI + "/api/subscribers/msisdn/{msisdn}",
		CanonicalOp: pc.OpSubscriberGet,
		Description: "Subscriber details by phone number. Read."},
	{Name: opTransactionGet, Method: "GET", Path: subscribersAPI + "/api/transactions/{transactionId}",
		Description: "Status of a transaction a write returned: asyncStatus DONE, ERROR or PENDING. Read."},
	{Name: opSIMActivateByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/activate",
		Mutates: true, CanonicalOp: pc.OpSIMActivate,
		Description: "Activate a SIM on a rate plan. Answers 201 with a transaction: pending until DONE. Write, never retried."},
	{Name: opSubscriberSuspendByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/suspend",
		Mutates: true, CanonicalOp: pc.OpSubscriberSuspend,
		Description: "Suspend a line. Write, never retried."},
	{Name: opSubscriberReactivateByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/reactivate",
		Mutates: true, CanonicalOp: pc.OpSubscriberRestore,
		Description: "Reactivate a suspended line. Write, never retried."},
	{Name: opSubscriberTerminateByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/terminate",
		Mutates: true, Irreversible: true, CanonicalOp: pc.OpSubscriberTerminate,
		Description: "Terminate a line. Cannot be undone. Write, never retried."},
	{Name: opSubscriberSIMSwapByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/sim-swap",
		Mutates: true, Irreversible: true,
		Description: "Move the line to another SIM (body: newSimSerial). The old SIM is permanently deactivated. Write, never retried."},
	{Name: opSubscriberNumberSwap, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/msisdn-swap",
		Mutates:     true,
		Description: "Change the line's phone number (body: msisdn). Write, never retried."},
	{Name: opSubscriberModifyByICCID, Method: "POST", Path: subscribersAPI + "/api/subscribers/sim-serial/{iccid}/modify",
		Mutates:     true,
		Description: "Change the rate plan or options of an active line. Write, never retried."},

	// UK portability (#177). The rules around dates, notifications and the
	// switching codes need UK Operations sign-off before any of these is used
	// for a customer; certification is where that is enforced.
	{Name: opUKPortInfo, Method: "GET", Path: subscribersAPI + "/api/portability/uk",
		Description: "A previous port or switch for a line (query: simSerial, portabilityType, portabilityMsisdn). Read. Refused in UAT: it is addressed by query."},
	{Name: opUKPortInRequest, Method: "POST", Path: subscribersAPI + "/api/portability/uk/sim-serial/{iccid}/request",
		Mutates:     true,
		Description: "Port a number in (or switch) onto an active line. Body: authorizationCode {type PAC|STAC, code}, portabilityMsisdn, wishedPortabilityDate. In UAT the number being ported must be a registered test number. Write, never retried."},
	{Name: opUKPortDateChange, Method: "POST", Path: subscribersAPI + "/api/portability/uk/sim-serial/{iccid}/portability-date/update",
		Mutates:     true,
		Description: "Move a pending port or switch to the closest date to newWishedPortabilityDate. Write, never retried."},
	{Name: opUKPortCancel, Method: "POST", Path: subscribersAPI + "/api/portability/uk/sim-serial/{iccid}/cancel",
		Mutates:     true,
		Description: "Cancel a pending port or switch (we are the recipient). Write, never retried."},
	{Name: opUKCodeRequest, Method: "POST", Path: subscribersAPI + "/api/portability/uk/sim-serial/{iccid}/{codeType}/request",
		Mutates: true, Secret: true,
		Description: "Issue a PAC or STAC (codeType) for a customer leaving. The answer carries the code and the switching text Ofcom requires us to send. Write, never retried."},

	// eSIM profile (#177), SIM management API.
	{Name: opESIMGet, Method: "GET", Path: simsAPI + "/api/esims/sim-serial/{iccid}",
		Description: "eSIM profile state (available, allocated, released, installed...). Read."},
	{Name: opESIMRelease, Method: "PATCH", Path: simsAPI + "/api/esims/sim-serial/{iccid}",
		Mutates: true, Secret: true,
		Description: "Release the eSIM profile for download. The answer carries the activation code and QR: deliver once to the customer, never store or log. Write, never retried."},

	// Webhooks (#178): register our callback URL with Transatel through the
	// platform, so the client secret never leaves Vault. Webhooks API 1.33.
	{Name: opWebhookList, Method: "GET", Path: webhooksAPI + "/api/webhooks", AccountLevel: true,
		Description: "The account's registered webhooks. Read."},
	{Name: opWebhookCreate, Method: "POST", Path: webhooksAPI + "/api/webhooks",
		Mutates: true, Secret: true, AccountLevel: true,
		Description: "Register a webhook. Body: mvnoRef, status active, targetUrl (our callback URL), secret (that URL's token, RUNBOOK 9.4), email, events. The body carries the secret: never stored. Write, never retried."},
	{Name: opWebhookUpdate, Method: "PUT", Path: webhooksAPI + "/api/webhooks/{webhookId}",
		Mutates: true, Secret: true, AccountLevel: true,
		Description: "Change a webhook (after rotating our callback URL: new targetUrl and secret together). Write, never retried."},
	{Name: opWebhookTest, Method: "POST", Path: webhooksAPI + "/api/webhooks/{webhookId}",
		Mutates: true, AccountLevel: true,
		Description: "Ask Transatel to send a test event to the webhook. Changes no line. Write, never retried."},
}

// Catalog returns a copy of the matrix.
func Catalog() []CatalogEntry { return append([]CatalogEntry(nil), catalog...) }

// lookup finds the entry a registered operation is, matching name, method and
// path. A row whose name is in the catalogue but whose method or path is not is
// not trusted as that entry: a read's name on a write's path must not make the
// write look like a read.
func lookup(name, method, path string) (CatalogEntry, bool) {
	for _, e := range catalog {
		if e.Name == strings.TrimSpace(name) && strings.EqualFold(e.Method, strings.TrimSpace(method)) &&
			strings.TrimRight(strings.TrimSpace(path), "/") == e.Path {
			return e, true
		}
	}
	return CatalogEntry{}, false
}

// ValidateCatalog checks the catalogue's invariants; run from a test.
func ValidateCatalog() error {
	seen := map[string]bool{}
	for _, e := range catalog {
		if seen[e.Name] {
			return fmt.Errorf("duplicate catalogue name %s", e.Name)
		}
		seen[e.Name] = true
		if e.Mutates != (e.Method != "GET") {
			return fmt.Errorf("%s: a GET must be a read and anything else a write", e.Name)
		}
		if e.CanonicalOp != "" && pc.MutatesProvisioningState(e.CanonicalOp) != e.Mutates {
			return fmt.Errorf("%s: disagrees with %s about whether it writes", e.Name, e.CanonicalOp)
		}
		if !strings.HasPrefix(e.Path, subscribersAPI+"/api/") && !strings.HasPrefix(e.Path, simsAPI+"/api/") &&
			!strings.HasPrefix(e.Path, webhooksAPI+"/api/") {
			return fmt.Errorf("%s: path %q is not under a known Transatel API", e.Name, e.Path)
		}
		if e.AccountLevel && strings.Contains(e.Path, "{iccid}") {
			return fmt.Errorf("%s: an account-level call must not name a line", e.Name)
		}
		if e.Secret && !e.Mutates {
			return fmt.Errorf("%s: only a write may answer with a credential here", e.Name)
		}
	}
	return nil
}
