package http

import (
	"context"
	"sync"
	"testing"
	"time"

	"zoikonex/identity-tenancy/internal/domain/mfa"
)

func TestMFASetupAtSignIn(t *testing.T) {
	w := newResetWorld(t)
	ctx := context.Background()
	id, email := w.person(oldPW)
	const begin, finish = "/v1/sessions/mfa/enrol", "/v1/sessions/mfa/activate"
	if err := w.h.mfaUC.SetRequireMFA(ctx, w.tenantID, true, id); err != nil {
		t.Fatal(err)
	}
	signIn := func() string {
		t.Helper()
		out := w.login(403, w.tenantID, email, oldPW)
		if out["code"] != "MFA_ENROLMENT_REQUIRED" || out["access_token"] != nil {
			t.Fatalf("%v", out)
		}
		return out["step_up_token"].(string)
	}
	code := func(secret any) string {
		t.Helper()
		c, err := mfa.Code(secret.(string), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	wrong := func(right string) string {
		if right[0] == '0' {
			return "1" + right[1:]
		}
		return "0" + right[1:]
	}
	send := func(token, code string) map[string]any { return map[string]any{"step_up_token": token, "code": code} }

	w.want(400, "BAD_REQUEST", "POST", begin, "", "", map[string]any{})
	w.want(401, "MFA_CHALLENGE_EXPIRED", "POST", begin, "", "", send("mfa_made_up", ""))

	// The token is no session, and no code works before a secret was given.
	token := signIn()
	w.want(401, "", "GET", "/v1/me", "", token, nil)
	w.want(409, "MFA_NO_PENDING_ENROLMENT", "POST", finish, "", "", send(token, "123456"))
	w.want(400, "BAD_REQUEST", "POST", finish, "", "", send(token, ""))

	first := w.want(200, "", "POST", begin, "", "", send(token, ""))
	if first["account"] != email {
		t.Fatalf("%v", first)
	}
	secret := w.want(200, "", "POST", begin, "", "", send(token, ""))["secret"]
	if secret == first["secret"] {
		t.Fatal("asking again gave the same secret")
	}

	// Wrong codes are counted, and a wrong one does not use the token up.
	for i := 0; i < mfa.MaxChallengeAttempts-1; i++ {
		w.want(401, "MFA_INVALID_CODE", "POST", finish, "", "", send(token, wrong(code(secret))))
	}
	w.want(429, "MFA_TOO_MANY_ATTEMPTS", "POST", finish, "", "", send(token, wrong(code(secret))))
	w.want(429, "MFA_TOO_MANY_ATTEMPTS", "POST", finish, "", "", send(token, code(secret)))

	// A suspended person cannot go on with a token from before.
	token = signIn()
	secret = w.want(200, "", "POST", begin, "", "", send(token, ""))["secret"]
	admin := w.token(w.tenantID, false, "role_tenant_admin")
	w.want(200, "", "POST", "/v1/users/"+id+"/suspend", w.tenantID, admin, map[string]any{"reason": "left"})
	w.want(401, "MFA_CHALLENGE_EXPIRED", "POST", finish, "", "", send(token, code(secret)))
	w.want(200, "", "POST", "/v1/users/"+id+"/restore", w.tenantID, admin, nil)

	// The token ends after its time.
	token = signIn()
	if _, err := w.pool.Exec(ctx, `UPDATE credential.mfa_challenges SET expires_at = NOW() - INTERVAL '1 second' WHERE token_hash = $1`, mfa.HashToken(token)); err != nil {
		t.Fatal(err)
	}
	w.want(401, "MFA_CHALLENGE_EXPIRED", "POST", begin, "", "", send(token, ""))

	// Two confirmations at once give one session.
	token = signIn()
	secret = w.want(200, "", "POST", begin, "", "", send(token, ""))["secret"]
	var wg sync.WaitGroup
	var mu sync.Mutex
	var won []map[string]any
	right := send(token, code(secret))
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if status, out := w.call("POST", finish, "", "", right); status == 200 {
				mu.Lock()
				won = append(won, out)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("%d sessions", len(won))
	}
	codes := won[0]["recovery_codes"].([]any)
	if len(codes) != mfa.RecoveryCodeCount {
		t.Fatalf("%d recovery codes", len(codes))
	}
	w.want(200, "", "GET", "/v1/me", "", won[0]["access_token"].(string), nil)
	w.want(401, "MFA_CHALLENGE_EXPIRED", "POST", finish, "", "", right)

	// From now on the password alone sets nothing up.
	out := w.login(401, w.tenantID, email, oldPW)
	owed := out["step_up_token"].(string)
	w.want(409, "MFA_ALREADY_ENROLLED", "POST", begin, "", "", send(owed, ""))
	w.want(409, "MFA_ALREADY_ENROLLED", "POST", finish, "", "", send(owed, code(secret)))
	w.want(200, "", "POST", "/v1/sessions/mfa", "", "", map[string]any{"step_up_token": owed, "mfa_code": codes[0]})
}
