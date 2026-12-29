package manualtask_test

import "context"

// allowSellable answers every product sellable (issue #226). Tests that do not
// exercise the catalogue sellability check attach it so they keep testing what
// they tested before; the check itself is covered by sellability tests.
type allowSellable struct{}

func (allowSellable) CheckSellable(context.Context, string, string) error { return nil }
