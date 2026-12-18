package postgres

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The outbox publishes an event under the name the domain gave it, and refuses
// (rolling the state change back) a name that is not domain.entity.action.vN.
// It used to rewrite every name it did not recognise into
// ordering.unknown.<name>.v1, so every order, provisioning and SIM event was
// published under a name no consumer subscribes to.
func TestEventNamesArePublishedAsTheDomainNamesThem(t *testing.T) {
	for _, name := range []string{
		"ordering.order.created.v1",
		"ordering.order.activated.v1",
		"ordering.order_item.created.v1",
		"provisioning.record.activated.v1",
		"sim.record.added_to_inventory.v1",
		"ordering.manual_task.completed.v1",
	} {
		got, err := eventName(name)
		if err != nil || got != name {
			t.Errorf("eventName(%q) = %q, %v; want it unchanged", name, got, err)
		}
	}
	for _, name := range []string{
		"OrderCreated",
		"OrderItemCreated",
		"ordering.order.created",
		"ordering.order.v1",
		"Ordering.Order.Created.v1",
		"ordering.order.created.v0",
		"",
	} {
		if got, err := eventName(name); !errors.Is(err, ErrNonCanonicalEventName) {
			t.Errorf("eventName(%q) = %q, %v; want ErrNonCanonicalEventName", name, got, err)
		}
	}
}

// Every event name the service emits must pass the outbox's check, or the use
// case that emits it fails every time. Use case tests run on an in-memory
// outbox and cannot see this, which is how "OrderItemCreated" went unnoticed.
func TestEveryEmittedEventHasACanonicalName(t *testing.T) {
	emitted := regexp.MustCompile(`(?:\.event\(|EventType:\s+|\bEvent[A-Za-z]*\s*=\s*)"([^"]+)"`)
	found := 0
	for _, root := range []string{"../../usecase", "../../domain"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range emitted.FindAllStringSubmatch(string(src), -1) {
				found++
				if _, err := eventName(m[1]); err != nil {
					t.Errorf("%s emits %q: %v", path, m[1], err)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// 8 order, 7 provisioning, 7 SIM, 6 manual-task and 1 order-item event.
	if found < 29 {
		t.Fatalf("only %d emitted events found; the pattern no longer matches the code", found)
	}
}
