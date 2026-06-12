// Package statemachine provides a generic, declarative finite state machine
// for enforcing domain lifecycle constraints in ZoikoNex (P1-3).
//
// Illegal transitions are rejected at the domain boundary and logged as evidence.
//
// Usage:
//
//	sm := statemachine.New("Order", statemachine.Transitions{
//	    "PENDING":      {"VALIDATING", "CANCELLED"},
//	    "VALIDATING":   {"CONFIRMED", "FAILED"},
//	    "CONFIRMED":    {"PROVISIONING", "CANCELLED"},
//	    "PROVISIONING": {"ACTIVE", "FAILED"},
//	    "ACTIVE":       {"COMPLETED", "CANCELLED"},
//	    "FAILED":       {},
//	    "CANCELLED":    {},
//	    "COMPLETED":    {},
//	})
//
//	if err := sm.Transition("PENDING", "CONFIRMED"); err != nil {
//	    // illegal transition — reject at service boundary
//	}
package statemachine

import "fmt"

// Transitions maps each state to the set of states it may transition to.
// States with no outgoing transitions have an empty slice.
type Transitions map[string][]string

// StateMachine enforces legal state transitions for a named domain entity.
type StateMachine struct {
	entityName  string
	transitions Transitions
	terminal    map[string]bool
}

// New creates a StateMachine for the given entity with the declared transition table.
func New(entityName string, t Transitions) *StateMachine {
	terminal := make(map[string]bool)
	for state, targets := range t {
		if len(targets) == 0 {
			terminal[state] = true
		}
		_ = state
	}
	return &StateMachine{
		entityName:  entityName,
		transitions: t,
		terminal:    terminal,
	}
}

// Transition checks whether transitioning from currentState to nextState is legal.
// Returns nil if the transition is allowed, or a descriptive error if it is not.
func (sm *StateMachine) Transition(currentState, nextState string) error {
	allowed, exists := sm.transitions[currentState]
	if !exists {
		return fmt.Errorf("statemachine(%s): unknown state %q", sm.entityName, currentState)
	}
	for _, a := range allowed {
		if a == nextState {
			return nil
		}
	}
	return &ErrIllegalTransition{
		Entity:   sm.entityName,
		From:     currentState,
		To:       nextState,
		Allowed:  allowed,
	}
}

// IsTerminal returns true if the given state has no outgoing transitions.
func (sm *StateMachine) IsTerminal(state string) bool {
	return sm.terminal[state]
}

// AllowedTransitions returns the set of states reachable from currentState.
func (sm *StateMachine) AllowedTransitions(currentState string) []string {
	return sm.transitions[currentState]
}

// ErrIllegalTransition is returned when a state transition is not permitted.
type ErrIllegalTransition struct {
	Entity  string
	From    string
	To      string
	Allowed []string
}

func (e *ErrIllegalTransition) Error() string {
	return fmt.Sprintf(
		"statemachine(%s): illegal transition from %q to %q; allowed: %v",
		e.Entity, e.From, e.To, e.Allowed,
	)
}

// ─── Pre-built state machines for ZoikoNex domains ───────────────────────────
// These are the canonical transition tables declared in ZN-ADR implementations.
// Domain packages import these and call Transition() in their aggregate methods.

// CustomerLifecycle is the state machine for the Customer aggregate (Domain 3).
var CustomerLifecycle = New("Customer", Transitions{
	"DRAFT":       {"PENDING_KYC", "TERMINATED"},
	"PENDING_KYC": {"ACTIVE", "TERMINATED"},
	"ACTIVE":      {"SUSPENDED", "TERMINATED"},
	"SUSPENDED":   {"ACTIVE", "TERMINATED"},
	"TERMINATED":  {},
})

// KYCCase is the state machine for KYC cases (Domain 5).
var KYCCase = New("KYCCase", Transitions{
	"DRAFT":     {"SUBMITTED"},
	"SUBMITTED": {"IN_REVIEW", "EXPIRED"},
	"IN_REVIEW": {"APPROVED", "REJECTED", "EXPIRED"},
	"APPROVED":  {}, // terminal — Class A immutable
	"REJECTED":  {},
	"EXPIRED":   {},
})

// Order is the state machine for orders (Domain 4).
var Order = New("Order", Transitions{
	"PENDING":      {"VALIDATING", "CANCELLED"},
	"VALIDATING":   {"CONFIRMED", "FAILED"},
	"CONFIRMED":    {"PROVISIONING", "CANCELLED"},
	"PROVISIONING": {"ACTIVE", "FAILED"},
	"ACTIVE":       {"COMPLETED", "CANCELLED"},
	"FAILED":       {},
	"CANCELLED":    {},
	"COMPLETED":    {},
})

// Provisioning is the state machine for provisioning records (Domain 5).
var Provisioning = New("Provisioning", Transitions{
	"PENDING":     {"IN_PROGRESS", "FAILED"},
	"IN_PROGRESS": {"ACTIVATED", "FAILED"},
	"ACTIVATED":   {"SUSPENDED", "DEACTIVATED"},
	"SUSPENDED":   {"ACTIVATED", "DEACTIVATED"},
	"DEACTIVATED": {},
	"FAILED":      {},
})

// SIM is the state machine for SIM/eSIM records (Domain 5).
var SIM = New("SIM", Transitions{
	"INVENTORY": {"ASSIGNED"},
	"ASSIGNED":  {"ACTIVATED", "INVENTORY"},
	"ACTIVATED": {"SUSPENDED", "TERMINATED", "REPLACED"},
	"SUSPENDED": {"ACTIVATED", "TERMINATED"},
	"REPLACED":  {},
	"TERMINATED": {},
})

// Invoice is the state machine for billing invoices (Domain 9).
// ISSUED is the Class A boundary — no monetary fields may be modified after this state.
var Invoice = New("Invoice", Transitions{
	"DRAFT":            {"PENDING_APPROVAL", "CANCELLED"},
	"PENDING_APPROVAL": {"ISSUED", "CANCELLED"},
	"ISSUED":           {"CANCELLED"}, // cancellation creates a credit note; direct field edits prohibited
	"CANCELLED":        {},
})

// Payment is the state machine for payment records (Domain 10).
var Payment = New("Payment", Transitions{
	"CREATED":    {"AUTHORISED", "FAILED"},
	"AUTHORISED": {"CAPTURED", "VOIDED"},
	"CAPTURED":   {"SETTLED", "REFUNDED"},
	"SETTLED":    {"REFUNDED"},
	"REFUNDED":   {},
	"FAILED":     {},
	"VOIDED":     {},
})

// OCSReservation is the state machine for prepaid balance reservations (Domain 7).
var OCSReservation = New("OCSReservation", Transitions{
	"REQUESTED": {"RESERVED", "REJECTED"},
	"RESERVED":  {"AUTHORISED", "TIMED_OUT"},
	"AUTHORISED": {"DEBITED", "REFUND_ISSUED"},
	"DEBITED":   {},
	"REFUND_ISSUED": {},
	"REJECTED":  {},
	"TIMED_OUT": {"REFUND_ISSUED"},
})
