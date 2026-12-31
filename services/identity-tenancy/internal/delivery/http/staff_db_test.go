package http

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zoiko/zoikonex/packages/platform/stepup"

	"zoikonex/identity-tenancy/internal/domain/mfa"
)

func TestStaffSuspension(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	other, _ := w.tenant()
	admin := w.token(w.tenantID, false, "role_tenant_admin")
	path := "/v1/users/" + id
	why := map[string]any{"reason": "left the company"}

	open := w.login(200, w.tenantID, email, oldPW)
	mine := open["access_token"].(string)
	w.want(200, "", "GET", "/v1/me", "", mine, nil)
	link := w.ask(w.tenantID, email)

	w.want(403, "", "POST", path+"/suspend", w.tenantID, w.token(w.tenantID, false, "tenant:user:create"), why)
	w.want(404, "NOT_FOUND", "POST", path+"/suspend", other, w.token(other, false, "role_tenant_admin"), why)
	w.want(400, "REASON_REQUIRED", "POST", path+"/suspend", w.tenantID, admin, map[string]any{"reason": " "})
	w.want(409, "ACCOUNT_STATUS_CHANGED", "POST", path+"/restore", w.tenantID, admin, nil)
	if out := w.want(200, "", "POST", path+"/suspend", w.tenantID, admin, why); out["status"] != "Suspended" {
		t.Fatalf("%v", out)
	}
	w.want(409, "ACCOUNT_STATUS_CHANGED", "POST", path+"/suspend", w.tenantID, admin, why)

	w.want(403, "ACCOUNT_NOT_ACTIVE", "POST", "/v1/sessions", w.tenantID, "", map[string]any{"email": email, "password": oldPW})
	w.want(401, "UNAUTHORIZED", "POST", "/v1/sessions", w.tenantID, "", map[string]any{"email": email, "password": "wrong-password-9"})
	w.want(401, "", "POST", "/v1/sessions/refresh", "", "", map[string]any{"refresh_token": open["refresh_token"]})
	w.want(401, "ACCOUNT_NOT_ACTIVE", "GET", "/v1/me", "", mine, nil)
	w.confirm(410, "LINK_INVALID", link, newPW, "")
	if w.ask(w.tenantID, email) != "" {
		t.Fatal("a suspended person was emailed a link")
	}

	if out := w.want(200, "", "POST", path+"/restore", w.tenantID, admin, nil); out["status"] != "Active" {
		t.Fatalf("%v", out)
	}
	w.login(200, w.tenantID, email, oldPW)

	var events, entries int
	if err := w.pool.QueryRow(context.Background(), `SELECT
		(SELECT COUNT(*) FROM audit.outbox WHERE aggregate_id::text = $1 AND event_type IN ('identity.user.suspended.v1', 'identity.user.unlocked.v1')),
		(SELECT COUNT(*) FROM audit.audit_trails WHERE payload_json->>'user_id' = $1 AND event_type IN ('STAFF_SUSPENDED', 'STAFF_RESTORED'))`, id).Scan(&events, &entries); err != nil {
		t.Fatal(err)
	}
	if events != 2 || entries != 2 {
		t.Fatalf("%d events, %d audit entries", events, entries)
	}
}

func TestStaffWhoMaySuspend(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	path, why := "/v1/users/"+id, map[string]any{"reason": "left the company"}
	admin := w.token(w.tenantID, false, "role_tenant_admin")

	// The platform's administrator does it for a tenant; nobody to themselves.
	root := w.token(uuid.NewString(), true, "role_platform_admin")
	w.want(200, "", "POST", path+"/suspend", w.tenantID, root, why)
	w.want(200, "", "POST", path+"/restore", w.tenantID, root, nil)
	manager := w.tokenFor(id, "tenant:user:manage")
	w.want(403, "OWN_ACCOUNT", "POST", path+"/suspend", w.tenantID, manager, why)

	// A manager who is not an administrator cannot touch one.
	made := w.want(201, "", "POST", "/v1/tenants/"+w.tenantID+"/admin-user", "", root,
		map[string]any{"email": "a-" + email, "full_name": "The Boss", "brand_id": w.brandID, "password": oldPW})
	w.want(403, "ADMINISTRATOR_REQUIRED", "POST", "/v1/users/"+made["user_id"].(string)+"/suspend", w.tenantID, manager, why)
	w.want(200, "", "POST", "/v1/users/"+made["user_id"].(string)+"/suspend", w.tenantID, admin, why)
}

func TestStaffLostSecondFactor(t *testing.T) {
	w := newResetWorld(t)
	id, email := w.person(oldPW)
	boss, _ := w.person(oldPW)
	path := "/v1/users/" + id + "/mfa/disable"
	open := w.login(200, w.tenantID, email, oldPW)
	secret, err := mfa.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{id, boss} {
		if _, err := w.pool.Exec(context.Background(), `UPDATE credential.authenticators SET mfa_secret = $2, mfa_enrolled_at = NOW() WHERE identity_id = $1::uuid`, who, secret); err != nil {
			t.Fatal(err)
		}
	}
	admin := w.tokenFor(boss, "role_tenant_admin")
	w.want(403, "STEP_UP_REQUIRED", "POST", path, w.tenantID, admin, nil)

	confirm := func(sub, purpose string) string {
		now := time.Now()
		s, err := w.jwt.SignToken(JWTClaims{Aud: stepup.Audience(purpose), StepUpSub: sub, Iat: now.Unix(), Nbf: now.Unix(), Exp: now.Add(10 * time.Minute).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	w.stepUp = confirm(id, stepup.StaffSecondFactor)
	w.want(403, "STEP_UP_REQUIRED", "POST", path, w.tenantID, admin, nil)
	w.stepUp = confirm(boss, stepup.WriteOff)
	w.want(403, "STEP_UP_REQUIRED", "POST", path, w.tenantID, admin, nil)

	w.stepUp = confirm(boss, stepup.StaffSecondFactor)
	if err := w.h.mfaUC.SetRequireMFA(context.Background(), w.tenantID, true, boss); err != nil {
		t.Fatal(err)
	}
	w.want(409, "MFA_REQUIRED_BY_TENANT", "POST", path, w.tenantID, admin, nil)
	if err := w.h.mfaUC.SetRequireMFA(context.Background(), w.tenantID, false, boss); err != nil {
		t.Fatal(err)
	}
	w.login(401, w.tenantID, email, oldPW) // a code is owed
	w.want(200, "", "POST", path, w.tenantID, admin, nil)
	w.want(401, "", "POST", "/v1/sessions/refresh", "", "", map[string]any{"refresh_token": open["refresh_token"]})
	w.login(200, w.tenantID, email, oldPW)
	w.want(409, "MFA_NOT_ENROLLED", "POST", path, w.tenantID, admin, nil)
	for _, u := range w.want(200, "", "GET", "/v1/users", w.tenantID, admin, nil)["users"].([]any) {
		if m := u.(map[string]any); m["has_second_factor"] != (m["user_id"] == boss) {
			t.Fatalf("%v", m)
		}
	}
}
