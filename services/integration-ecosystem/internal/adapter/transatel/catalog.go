package transatel

import (
	"fmt"
	"strings"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

// The capability matrix this adapter ships: every connectivity-management
// subscribers call ZoikoNex makes, from the public spec (1.43). Paths are
// relative to the connector's base_url,
// https://api.transatel.com/connectivity-management/subscribers. Seeding
// registers them all UNCERTIFIED (POST /v1/connectors/{id}/operations/seed).

const (
	opTransactionGet           = "transatel_transaction_get"
	opSubscriberSIMSwapByICCID = "transatel_subscriber_sim_swap_by_iccid"
	opSubscriberNumberSwap     = "transatel_subscriber_msisdn_swap_by_iccid"
	opSubscriberModifyByICCID  = "transatel_subscriber_modify_by_iccid"
)

// CatalogEntry is one Transatel call.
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
	Description string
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
	{Name: opSubscriberGetByICCID, Method: "GET", Path: "/api/subscribers/sim-serial/{iccid}",
		CanonicalOp: pc.OpSubscriberGet,
		Description: "Subscriber details by SIM serial: status, number, rate plan. Read."},
	{Name: opSubscriberGetByMSISDN, Method: "GET", Path: "/api/subscribers/msisdn/{msisdn}",
		CanonicalOp: pc.OpSubscriberGet,
		Description: "Subscriber details by phone number. Read."},
	{Name: opTransactionGet, Method: "GET", Path: "/api/transactions/{transactionId}",
		Description: "Status of a transaction a write returned: asyncStatus DONE, ERROR or PENDING. Read."},
	{Name: opSIMActivateByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/activate",
		Mutates: true, CanonicalOp: pc.OpSIMActivate,
		Description: "Activate a SIM on a rate plan. Answers 201 with a transaction: pending until DONE. Write, never retried."},
	{Name: opSubscriberSuspendByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/suspend",
		Mutates: true, CanonicalOp: pc.OpSubscriberSuspend,
		Description: "Suspend a line. Write, never retried."},
	{Name: opSubscriberReactivateByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/reactivate",
		Mutates: true, CanonicalOp: pc.OpSubscriberRestore,
		Description: "Reactivate a suspended line. Write, never retried."},
	{Name: opSubscriberTerminateByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/terminate",
		Mutates: true, Irreversible: true, CanonicalOp: pc.OpSubscriberTerminate,
		Description: "Terminate a line. Cannot be undone. Write, never retried."},
	{Name: opSubscriberSIMSwapByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/sim-swap",
		Mutates: true, Irreversible: true,
		Description: "Move the line to another SIM (body: newSimSerial). The old SIM is permanently deactivated. Write, never retried."},
	{Name: opSubscriberNumberSwap, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/msisdn-swap",
		Mutates:     true,
		Description: "Change the line's phone number (body: msisdn). Write, never retried."},
	{Name: opSubscriberModifyByICCID, Method: "POST", Path: "/api/subscribers/sim-serial/{iccid}/modify",
		Mutates:     true,
		Description: "Change the rate plan or options of an active line. Write, never retried."},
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
		if !strings.HasPrefix(e.Path, "/api/") {
			return fmt.Errorf("%s: path %q is not under /api/", e.Name, e.Path)
		}
	}
	return nil
}
