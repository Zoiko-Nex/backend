package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zoikonex/identity-tenancy/internal/repository/postgres"
)

// authorization.role_members keys on UUID columns, so a non-UUID user_id used to
// travel all the way to Postgres and come back as a 500 INTERNAL_ERROR. The
// tenant console sent an email address here whenever its users table hadn't
// loaded real user ids, which is what surfaced as "failed to assign role".
func TestAssignRoleMember_RejectsNonUUIDIdentifiers(t *testing.T) {
	const validUUID = "b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9d"

	cases := []struct {
		name   string
		roleID string
		userID string
	}{
		{"email as user_id", validUUID, "ayush@example.com"},
		{"prefixed id as user_id", validUUID, "usr_1"},
		{"empty user_id", validUUID, ""},
		{"non-uuid role id", "role_1", validUUID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// userRepo/authzUC are never reached: validation returns first.
			h := &HTTPHandler{authzUC: &fakeAuthzUsecase{}}
			req := httptest.NewRequest(http.MethodPost, "/v1/roles/"+tc.roleID+"/members",
				strings.NewReader(`{"user_id":"`+tc.userID+`"}`))
			req.SetPathValue("id", tc.roleID)
			req = req.WithContext(context.WithValue(req.Context(), postgres.TenantIDKey, "tn_1"))
			rec := httptest.NewRecorder()

			h.AssignRoleMember(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// A role id that is a well-formed UUID but doesn't belong to the caller's tenant
// must not bind: otherwise knowing a bare UUID would be enough to grant a role
// across a tenant boundary.
func TestAssignRoleMember_RejectsRoleOutsideCallerTenant(t *testing.T) {
	h := &HTTPHandler{authzUC: &fakeAuthzUsecase{}} // ListRoles returns no roles
	req := httptest.NewRequest(http.MethodPost, "/v1/roles/x/members",
		strings.NewReader(`{"user_id":"b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9d"}`))
	req.SetPathValue("id", "3f2504e0-4f89-41d3-9a0c-0305e82c3301")
	req = req.WithContext(context.WithValue(req.Context(), postgres.TenantIDKey, "tn_1"))
	rec := httptest.NewRecorder()

	h.AssignRoleMember(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestIsUUID(t *testing.T) {
	valid := []string{
		"b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9d",
		"B9DDB87C-08F2-4DF7-A4C3-3E59CCFA7C9D",
	}
	for _, s := range valid {
		if !isUUID(s) {
			t.Errorf("expected %q to be a valid UUID", s)
		}
	}

	invalid := []string{
		"",
		"usr_1",
		"ayush@example.com",
		"b9ddb87c08f24df7a4c33e59ccfa7c9d",                     // no dashes
		"b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9",                  // too short
		"b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9dd",                // too long
		"b9ddb87c-08f2-4df7-a4c3-3e59ccfa7c9z",                 // non-hex
		"b9ddb87c_08f2_4df7_a4c3_3e59ccfa7c9d",                 // wrong separators
		"'; DROP TABLE authorization.role_members; --        ", // 36 chars, not hex
	}
	for _, s := range invalid {
		if isUUID(s) {
			t.Errorf("expected %q to be rejected", s)
		}
	}
}
