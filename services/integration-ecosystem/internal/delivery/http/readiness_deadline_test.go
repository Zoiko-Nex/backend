package http

import (
	"testing"

	domcap "zoikonex/integration-ecosystem/internal/domain/capability"
)

// Reads cannot pend, so they never need a deadline; an operation the catalogue
// does not know is treated as a write, because unknown is not proof of a read.
func TestWriteDeadlineCoverage(t *testing.T) {
	deadline := 600
	ops := []domcap.Operation{
		{OperationName: "nexus_subscriber_information"},                                      // read
		{OperationName: "nexus_subscriber_deactivate", CompletionDeadlineSeconds: &deadline}, // write, set
		{OperationName: "nexus_port_activate"},                                               // write, unset
		{OperationName: "something_not_in_the_catalogue"},                                    // unknown
	}
	writes, missing := writeDeadlineCoverage(ops)
	if writes != 3 {
		t.Errorf("writes = %d, want 3", writes)
	}
	if len(missing) != 2 || missing[0] != "nexus_port_activate" || missing[1] != "something_not_in_the_catalogue" {
		t.Errorf("missing = %v", missing)
	}
}
