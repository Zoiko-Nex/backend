package manualtask_test

import "context"

// allowSellable answers every product sellable (issue #226). Tests that do not
// exercise the catalogue sellability check attach it so they keep testing what
// they tested before; the check itself is covered by sellability tests.
type allowSellable struct{}

func (allowSellable) CheckSellable(context.Context, string, string) error { return nil }

// CheckOrderable answers every product orderable (issue #230); the ACTIVE-only
// rule itself is covered by the order usecase's sellability tests.
func (allowSellable) CheckOrderable(context.Context, string, string) error { return nil }
