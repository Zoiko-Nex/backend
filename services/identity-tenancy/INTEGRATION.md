# Route → Role binding with URL dedup — wiring guide

Two files are drop-in as-is:

- `internal/domain/authorization/routebinding.go` — entity + canonicalizer (no external deps, tested)
- `internal/domain/authorization/routebinding_test.go`
- `migrations/000013_route_role_bindings.{up,down}.sql`

The three snippets below wire it through your existing repository / usecase /
HTTP layers. They follow the conventions already in the codebase
(`respondError`, `respondJSON`, `GetTenantID`, `RoleRepository.GetByName`,
`uuid.New()`).

---

## 1. Repository interface + Postgres impl

Add to `internal/domain/authorization/repository.go`:

```go
type RouteRoleBindingRepository interface {
	Create(ctx context.Context, b *RouteRoleBinding) error
	// GetByCanonicalKey returns the existing binding for this tenant+key, or
	// (nil, nil) when none exists. This is the dedup lookup.
	GetByCanonicalKey(ctx context.Context, tenantID, canonicalKey string) (*RouteRoleBinding, error)
	ListByTenant(ctx context.Context, tenantID string) ([]RouteRoleBinding, error)
}
```

Postgres impl — new file `internal/repository/postgres/route_binding.go`:

```go
package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zoikonex/identity-tenancy/internal/domain/authorization"
)

type RouteRoleBindingRepo struct{ pool *pgxpool.Pool }

func NewRouteRoleBindingRepo(pool *pgxpool.Pool) *RouteRoleBindingRepo {
	return &RouteRoleBindingRepo{pool: pool}
}

func (r *RouteRoleBindingRepo) Create(ctx context.Context, b *authorization.RouteRoleBinding) error {
	const q = `
		INSERT INTO "authorization".route_role_bindings
			(id, tenant_id, role_id, role_name, raw_url, canonical_key, host, resource_path, action, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`
	_, err := r.pool.Exec(ctx, q,
		b.ID, b.TenantID, b.RoleID, b.RoleName, b.RawURL, b.CanonicalKey,
		b.Host, b.ResourcePath, b.Action, b.CreatedBy)
	return err
}

func (r *RouteRoleBindingRepo) GetByCanonicalKey(ctx context.Context, tenantID, key string) (*authorization.RouteRoleBinding, error) {
	const q = `
		SELECT id, tenant_id, role_id, role_name, raw_url, canonical_key, host, resource_path, action, created_at
		FROM "authorization".route_role_bindings
		WHERE tenant_id = $1 AND canonical_key = $2`
	var b authorization.RouteRoleBinding
	err := r.pool.QueryRow(ctx, q, tenantID, key).Scan(
		&b.ID, &b.TenantID, &b.RoleID, &b.RoleName, &b.RawURL, &b.CanonicalKey,
		&b.Host, &b.ResourcePath, &b.Action, &b.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *RouteRoleBindingRepo) ListByTenant(ctx context.Context, tenantID string) ([]authorization.RouteRoleBinding, error) {
	const q = `
		SELECT id, tenant_id, role_id, role_name, raw_url, canonical_key, host, resource_path, action, created_at
		FROM "authorization".route_role_bindings
		WHERE tenant_id = $1 ORDER BY created_at DESC`
	rows, err := r.pool.Query(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []authorization.RouteRoleBinding
	for rows.Next() {
		var b authorization.RouteRoleBinding
		if err := rows.Scan(&b.ID, &b.TenantID, &b.RoleID, &b.RoleName, &b.RawURL,
			&b.CanonicalKey, &b.Host, &b.ResourcePath, &b.Action, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
```

---

## 2. Usecase — the dedup check

Add a method to `AuthorizationUsecase` (interface in
`internal/usecase/authorization/authorization.go`) and its concrete type:

```go
// BindRoleToRoute resolves the role by name, canonicalizes the URL, and — if a
// semantically equivalent route is already bound — returns ErrRouteAlreadyBound
// wrapping the existing binding so the handler can surface it. Otherwise it
// persists a new binding.
func (uc *authorizationUsecase) BindRoleToRoute(
	ctx context.Context, tenantID, roleName, rawURL, createdBy string,
) (*authorization.RouteRoleBinding, error) {

	role, err := uc.roleRepo.GetByName(ctx, tenantID, roleName)
	if err != nil {
		return nil, err // role must exist first (create it via CreateRole)
	}

	b := &authorization.RouteRoleBinding{
		ID:        uuid.New().String(),
		TenantID:  tenantID,
		RoleID:    role.ID,
		RoleName:  role.Name,
		RawURL:    rawURL,
		CreatedBy: createdBy,
	}
	b.ApplyFingerprint()
	if err := b.Validate(); err != nil {
		return nil, err
	}

	// Dedup: does an equivalent route already exist?
	if existing, err := uc.routeRepo.GetByCanonicalKey(ctx, tenantID, b.CanonicalKey); err != nil {
		return nil, err
	} else if existing != nil {
		// Carry the existing binding out via a wrapped error the handler unwraps.
		return existing, authorization.ErrRouteAlreadyBound
	}

	if err := uc.routeRepo.Create(ctx, b); err != nil {
		return nil, err
	}
	return b, nil
}
```

(Add `routeRepo authorization.RouteRoleBindingRepository` to the usecase struct
and its constructor, and wire `NewRouteRoleBindingRepo(pool)` in
`cmd/server/main.go` where the other repos are constructed.)

---

## 3. HTTP handler — "already saved, show other form"

New handler in `internal/delivery/http/handlers.go`. Register it under your
super-admin-guarded routes (e.g. `POST /v1/authorization/route-bindings`).

```go
func (h *HTTPHandler) BindRoleToRoute(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r.Context())

	var req struct {
		RoleName string `json:"role_name"`
		URL      string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.respondError(w, http.StatusBadRequest, "INVALID_BODY", "Malformed request body.")
		return
	}

	createdBy := GetUserID(r.Context()) // whatever your context accessor is
	binding, err := h.authzUC.BindRoleToRoute(r.Context(), tenantID, req.RoleName, req.URL, createdBy)

	if errors.Is(err, authorization.ErrRouteAlreadyBound) {
		// binding here is the EXISTING record. 409 + the saved binding so the
		// frontend renders the "this route is already assigned" form variant.
		h.respondJSON(w, http.StatusConflict, map[string]any{
			"code":            "ROUTE_ALREADY_BOUND",
			"message":         "An equivalent route is already assigned to a role.",
			"match":           string(authorization.MatchEquivalent),
			"existing":        binding,
			"attempted_url":   req.URL,
			"canonical_key":   binding.CanonicalKey,
		})
		return
	}
	if err != nil {
		h.respondError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not bind role to route.")
		return
	}
	h.respondJSON(w, http.StatusCreated, binding)
}
```

The frontend switches on the `409 ROUTE_ALREADY_BOUND` response: instead of the
create form it renders the read/edit form pre-filled from `existing` (role name,
the original `raw_url`, when it was created), giving the admin the choice to keep
or replace the existing binding.

### Optional: a "preview before submit" endpoint

If you want the frontend to warn *as the admin types* rather than on submit, add
a `GET /v1/authorization/route-bindings/lookup?url=...` that canonicalizes and
runs `GetByCanonicalKey`, returning `{ match, existing }` without writing.

---

## How the four example URLs behave

All four canonicalize to key `mysite.com|products|edit`:

| Input URL                          | host       | resource   | action | key                        |
|------------------------------------|------------|------------|--------|----------------------------|
| `mysite.com/products/{id}?edit=yes`| mysite.com | products   | edit   | `mysite.com\|products\|edit` |
| `mysite.com/products_edit/id`      | mysite.com | products   | edit   | `mysite.com\|products\|edit` |
| `mysite.com/products/{id}/edit`    | mysite.com | products   | edit   | `mysite.com\|products\|edit` |
| `mysite.com/products/edit/{id}`    | mysite.com | products   | edit   | `mysite.com\|products\|edit` |

So the first one creates the binding; the other three come back as
`409 ROUTE_ALREADY_BOUND` carrying the saved "Product Edit" binding.

---

## Honest limitations (please read before relying on it)

The canonicalizer is heuristic — it is pattern-matching URL shapes, not
understanding your routing table. Two failure modes to be aware of:

1. **Slug identifiers look like resources.** `mysite.com/products/blue-widget/edit`
   treats `blue-widget` as part of the resource, so it will *not* match
   `mysite.com/products/{id}/edit`. If real instance identifiers can be slugs,
   either standardize the URLs the admin pastes (use `{id}`), or add the known
   slug positions to your input convention. Numeric ids, UUIDs, `{id}`, `:id`
   are all handled; free-text slugs cannot be told apart from sub-resources.

2. **Verb-shaped nouns.** A resource literally named `edit`, `new`, `search`
   etc. will be read as an action. Extend/trim `actionSynonyms` and
   `idParamNames` (they're package vars) to fit your URL conventions.

Because of these, the recommended UX is *suggest, don't silently merge*: the 409
shows the admin the existing binding and lets them decide. The unique index is a
correctness backstop, not the primary UX. If you later want tighter matching,
the natural upgrade is to feed the canonicalizer your actual route patterns
(from the frontend router) so `resource`/`action` come from a known table
instead of heuristics — happy to help with that if you go there.
