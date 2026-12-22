package configguard

import "testing"

func TestRequireDevEnvironment(t *testing.T) {
	for _, env := range []string{"development", "dev", "local", "test", "sandbox", " Dev "} {
		if err := RequireDevEnvironment(env); err != nil {
			t.Errorf("%q: unexpected refusal: %v", env, err)
		}
	}
	for _, env := range []string{"", "production", "prod", "staging", "uat", "anything"} {
		if err := RequireDevEnvironment(env); err == nil {
			t.Errorf("%q: seeding must be refused", env)
		}
	}
}
