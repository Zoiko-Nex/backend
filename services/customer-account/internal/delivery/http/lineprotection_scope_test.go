package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dom "zoikonex/customer-account/internal/domain/lineprotection"
	lpUC "zoikonex/customer-account/internal/usecase/lineprotection"
)

// stubLP answers the two writes the permission checks guard; any other call
// panics through the nil embedded interface.
type stubLP struct {
	lpUC.Usecase
	called bool
}

func (s *stubLP) ChangeProtection(context.Context, lpUC.ChangeProtectionInput) (*dom.Protection, error) {
	s.called = true
	return &dom.Protection{}, nil
}
func (s *stubLP) CreateProtection(context.Context, lpUC.CreateProtectionInput) (*dom.Protection, error) {
	s.called = true
	return &dom.Protection{}, nil
}

// D08 A2.4: lock, unlock and manage are separate permissions.
func TestUnitLockAndUnlockNeedSeparatePermissions(t *testing.T) {
	cases := []struct {
		name  string
		roles []string
		body  string
		want  int
	}{
		{"lock with lock", []string{ScopeLineLock}, `{"version":1,"sim_change_lock":{"locked":true,"reason":"customer asked"}}`, http.StatusOK},
		{"unlock with lock only", []string{ScopeLineLock}, `{"version":1,"sim_change_lock":{"locked":false,"reason":"customer asked"}}`, http.StatusForbidden},
		{"unlock with unlock", []string{ScopeLineUnlock}, `{"version":1,"port_out_lock":{"locked":false,"reason":"customer asked"}}`, http.StatusOK},
		{"lock one, unlock other, lock only", []string{ScopeLineLock}, `{"version":1,"port_out_lock":{"locked":true,"reason":"r"},"sim_change_lock":{"locked":false,"reason":"r"}}`, http.StatusForbidden},
		{"new PIN with lock only", []string{ScopeLineLock}, `{"version":1,"pin":"482913"}`, http.StatusForbidden},
		{"new PIN with manage", []string{ScopeLineManage}, `{"version":1,"pin":"482913"}`, http.StatusOK},
		{"manage does not unlock", []string{ScopeLineManage}, `{"version":1,"sim_change_lock":{"locked":false,"reason":"r"}}`, http.StatusForbidden},
		{"tenant wildcard", []string{"customer:*"}, `{"version":1,"sim_change_lock":{"locked":false,"reason":"r"}}`, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			uc := &stubLP{}
			h := &HTTPHandler{lineProtectionUC: uc}
			r := httptest.NewRequest(http.MethodPatch, "/v1/line-protections/p1", strings.NewReader(c.body))
			r = r.WithContext(context.WithValue(r.Context(), claimsKey, &JWTClaims{Roles: c.roles}))
			w := httptest.NewRecorder()
			h.ChangeLineProtection(w, r)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body.String())
			}
			if uc.called != (c.want == http.StatusOK) {
				t.Errorf("usecase called = %v", uc.called)
			}
		})
	}
}

func TestUnitRegisteringALockedLineNeedsTheLockPermission(t *testing.T) {
	body := `{"msisdn":"6465550100","sim_change_lock":{"locked":true,"reason":"customer asked"}}`
	for roles, want := range map[string]int{ScopeLineManage: http.StatusForbidden, ScopeLineManage + "," + ScopeLineLock: http.StatusCreated} {
		uc := &stubLP{}
		h := &HTTPHandler{lineProtectionUC: uc}
		r := httptest.NewRequest(http.MethodPost, "/v1/accounts/a1/line-protections", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), claimsKey, &JWTClaims{Roles: strings.Split(roles, ",")}))
		w := httptest.NewRecorder()
		h.CreateLineProtection(w, r)
		if w.Code != want {
			t.Errorf("roles %s: status %d, want %d", roles, w.Code, want)
		}
	}
}

// Safe Connections records are for a chosen handler only: an administrator or
// a customer:* role does not pass, only the permission granted by name.
func TestUnitSafeConnectionsNeedsTheGrantByName(t *testing.T) {
	cases := []struct {
		roles []string
		want  int
	}{
		{[]string{ScopeSafeConnections}, http.StatusOK},
		{[]string{"role_tenant_admin"}, http.StatusForbidden},
		{[]string{"role_platform_admin"}, http.StatusForbidden},
		{[]string{"customer:*"}, http.StatusForbidden},
		{[]string{"*"}, http.StatusForbidden},
		{[]string{ScopeLineManage}, http.StatusForbidden},
	}
	for _, c := range cases {
		reached := false
		h := RequireExplicitScope(ScopeSafeConnections)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached = true
			w.WriteHeader(http.StatusOK)
		}))
		r := httptest.NewRequest(http.MethodGet, "/v1/safe-connections-cases", nil)
		r = r.WithContext(context.WithValue(r.Context(), claimsKey, &JWTClaims{Roles: c.roles}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want || reached != (c.want == http.StatusOK) {
			t.Errorf("%v: status %d (reached %v), want %d", c.roles, w.Code, reached, c.want)
		}
	}
}
