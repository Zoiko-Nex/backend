package http

import (
	"net/http"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/stepup"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/usecase/recurring"
)

// requireStepUp lets a person through only when they confirmed this kind of
// action with their second factor in the last minutes (identity-tenancy, POST
// /v1/me/step-up). A machine goes on to the handler, which refuses it.
func requireStepUp(v *JWTVerifier, purpose string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			who := person(r)
			if who == "" {
				next(w, r)
				return
			}
			c, err := v.verify(r.Header.Get(stepup.Header), stepup.Audience(purpose))
			if err != nil || c.StepUpSub != who {
				writeError(w, http.StatusForbidden, "STEP_UP_REQUIRED",
					"confirm with your authenticator app first: POST /v1/me/step-up at identity-tenancy, purpose "+purpose+", then send its token in "+stepup.Header)
				return
			}
			next(w, r.WithContext(recurring.WithConfirmation(r.Context(), time.Unix(c.Iat, 0))))
		}
	}
}
