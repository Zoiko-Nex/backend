package authorization

import (
	"testing"
)

func validRule() PolicyRule {
	return PolicyRule{Effect: "Allow", ActionPattern: "billing:invoice:read", ResourcePattern: "*"}
}

func validPolicy() AccessPolicy {
	return AccessPolicy{
		ID:          "pol_1",
		TenantID:    "tn_1",
		Name:        "billing-read",
		SubjectType: "User",
		SubjectID:   "usr_1",
		Rules:       []PolicyRule{validRule()},
	}
}

func TestRole_Validate(t *testing.T) {
	tests := []struct {
		name    string
		role    Role
		wantErr bool
	}{
		{"valid role", Role{ID: "role_1", TenantID: "tn_1", Name: "admin"}, false},
		{"missing id", Role{TenantID: "tn_1", Name: "admin"}, true},
		{"missing tenant id", Role{ID: "role_1", Name: "admin"}, true},
		{"missing name", Role{ID: "role_1", TenantID: "tn_1"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.role.Validate()
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestPermission_Validate(t *testing.T) {
	tests := []struct {
		name    string
		perm    Permission
		wantErr error
	}{
		{"valid permission", Permission{ID: "perm_1", Action: "billing:invoice:read", ResourcePattern: "*"}, nil},
		{"missing id", Permission{Action: "billing:invoice:read", ResourcePattern: "*"}, nil},
		{"invalid action format", Permission{ID: "perm_1", Action: "not-namespaced", ResourcePattern: "*"}, ErrInvalidActionFormat},
		{"missing resource pattern", Permission{ID: "perm_1", Action: "billing:invoice:read"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.perm.Validate()
			if tt.name == "missing id" || tt.name == "missing resource pattern" {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestAccessPolicy_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(p *AccessPolicy)
		wantErr error
	}{
		{"valid policy", func(p *AccessPolicy) {}, nil},
		{"invalid subject type", func(p *AccessPolicy) { p.SubjectType = "Robot" }, ErrInvalidPolicySubj},
		{"missing subject id", func(p *AccessPolicy) { p.SubjectID = "" }, nil},
		{"no rules", func(p *AccessPolicy) { p.Rules = nil }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validPolicy()
			tt.mutate(&p)
			err := p.Validate()
			if tt.name == "missing subject id" || tt.name == "no rules" {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestAccessPolicy_SignatureRoundTrip(t *testing.T) {
	key := []byte("secret-signing-key")

	t.Run("generated signature verifies successfully", func(t *testing.T) {
		p := validPolicy()
		sig, err := p.GenerateSignature(key)
		if err != nil {
			t.Fatalf("unexpected error generating signature: %v", err)
		}
		p.Signature = sig
		if err := p.Verify(key); err != nil {
			t.Fatalf("expected signature to verify, got %v", err)
		}
	})

	t.Run("tampered rules fail verification", func(t *testing.T) {
		p := validPolicy()
		sig, err := p.GenerateSignature(key)
		if err != nil {
			t.Fatalf("unexpected error generating signature: %v", err)
		}
		p.Signature = sig
		p.Rules = append(p.Rules, PolicyRule{Effect: "Allow", ActionPattern: "billing:invoice:write", ResourcePattern: "*"})

		err = p.Verify(key)
		if err != ErrPolicySignature {
			t.Fatalf("expected ErrPolicySignature, got %v", err)
		}
	})

	t.Run("wrong key fails verification", func(t *testing.T) {
		p := validPolicy()
		sig, err := p.GenerateSignature(key)
		if err != nil {
			t.Fatalf("unexpected error generating signature: %v", err)
		}
		p.Signature = sig

		err = p.Verify([]byte("different-key"))
		if err != ErrPolicySignature {
			t.Fatalf("expected ErrPolicySignature, got %v", err)
		}
	})
}

func TestAccessPolicy_Publish(t *testing.T) {
	key := []byte("secret-signing-key")

	t.Run("publishes a valid policy", func(t *testing.T) {
		p := validPolicy()
		event, err := p.Publish(key)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.Signature == "" {
			t.Errorf("expected signature to be set")
		}
		if p.Version != 1 {
			t.Errorf("expected version 1, got %d", p.Version)
		}
		if event.EventType != "PolicyPublished" {
			t.Errorf("expected event type PolicyPublished, got %s", event.EventType)
		}
		if err := p.Verify(key); err != nil {
			t.Errorf("expected published policy signature to verify: %v", err)
		}
	})

	t.Run("invalid policy is rejected before signing", func(t *testing.T) {
		p := validPolicy()
		p.SubjectType = "Robot"
		_, err := p.Publish(key)
		if err != ErrInvalidPolicySubj {
			t.Fatalf("expected ErrInvalidPolicySubj, got %v", err)
		}
		if p.Signature != "" {
			t.Errorf("expected no signature to be set on rejected policy")
		}
	})
}

func TestGroup_Validate(t *testing.T) {
	tests := []struct {
		name    string
		group   Group
		wantErr bool
	}{
		{"valid group", Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}, false},
		{"missing id", Group{TenantID: "tn_1", Name: "admins"}, true},
		{"missing tenant id", Group{ID: "grp_1", Name: "admins"}, true},
		{"missing name", Group{ID: "grp_1", TenantID: "tn_1"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.group.Validate()
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestGroupDomainService_AddUserToGroup(t *testing.T) {
	svc := NewGroupDomainService()
	g := &Group{ID: "grp_1", TenantID: "tn_1", Name: "admins"}

	t.Run("active user can join", func(t *testing.T) {
		if err := svc.AddUserToGroup(g, "Active"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("terminated user cannot join", func(t *testing.T) {
		if err := svc.AddUserToGroup(g, "Terminated"); err == nil {
			t.Fatalf("expected error for terminated user")
		}
	})
}
