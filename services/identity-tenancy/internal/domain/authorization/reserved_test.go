package authorization

import "testing"

func TestIsPlatformLevelAction(t *testing.T) {
	platform := []string{"*", "*:*", "platform:*", "platform:admin:write", "Platform:Tenants:Write", "platform", "role_platform_admin", "Platform Owner", "super_admin"}
	for _, p := range platform {
		if !IsPlatformLevelAction(p) {
			t.Errorf("IsPlatformLevelAction(%q) = false, want true", p)
		}
	}
	tenant := []string{"billing:invoice:read", "customer:*", "tenant:auth:write", "platformer:x:y"}
	for _, p := range tenant {
		if IsPlatformLevelAction(p) {
			t.Errorf("IsPlatformLevelAction(%q) = true, want false", p)
		}
	}
}
