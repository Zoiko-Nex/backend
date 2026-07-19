package authorization

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ─── RouteRoleBinding entity ─────────────────────────────────────────────────
//
// A super-admin binds a role to a *URL* (a "route"). Because the same logical
// operation can be written many different ways —
//
//	mysite.com/products/{id}?edit=yes
//	mysite.com/products_edit/id
//	mysite.com/products/{id}/edit
//	mysite.com/products/edit/{id}
//
// — we do not dedupe on the raw string. We reduce each URL to a canonical
// Fingerprint (host + resource + action) and dedupe on that. The raw URL the
// admin typed is preserved for display; CanonicalKey is what the DB unique
// index and the "already saved" lookup use.
type RouteRoleBinding struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	RoleID       string    `json:"role_id"`
	RoleName     string    `json:"role_name"`      // denormalized for display
	RawURL       string    `json:"raw_url"`        // exactly what the admin typed
	CanonicalKey string    `json:"canonical_key"`  // host|resource|action — unique per tenant
	Host         string    `json:"host"`
	ResourcePath string    `json:"resource_path"`  // "products", "products/reviews"
	Action       string    `json:"action"`         // edit | create | delete | view | list | ...
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// ErrRouteAlreadyBound is returned by the usecase when a semantically
// equivalent route already has a binding. The handler unwraps the carried
// binding so the frontend can render the "this route is already assigned to
// <role>" form instead of a fresh create form.
var ErrRouteAlreadyBound = errors.New("an equivalent route is already bound to a role")

// Validate checks a binding before persistence.
func (b *RouteRoleBinding) Validate() error {
	if b.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if b.RoleID == "" {
		return errors.New("role ID is required")
	}
	if b.RawURL == "" {
		return errors.New("url is required")
	}
	return nil
}

// ApplyFingerprint fills the derived fields from RawURL. Call this before
// Validate/persist and before the dedup lookup.
func (b *RouteRoleBinding) ApplyFingerprint() {
	fp := Canonicalize(b.RawURL)
	b.CanonicalKey = fp.Key
	b.Host = fp.Host
	b.ResourcePath = strings.Join(fp.Resource, "/")
	b.Action = fp.Action
}

// ─── Canonicalization vocabulary ────────────────────────────────────────────
//
// The two tuning knobs. They are package vars, not consts, so bootstrap code
// can extend them (e.g. add product-specific verbs) without editing this file.

// actionSynonyms maps every verb we recognize to its canonical form. Anything
// not in this map is treated as a resource noun.
var actionSynonyms = map[string]string{
	"edit": "edit", "update": "edit", "modify": "edit", "patch": "edit",
	"create": "create", "new": "create", "add": "create", "register": "create",
	"delete": "delete", "remove": "delete", "destroy": "delete", "archive": "delete",
	"view": "view", "show": "view", "detail": "view", "details": "view",
	"get": "view", "read": "view", "preview": "view",
	"list": "list", "index": "list", "all": "list", "search": "list", "browse": "list",
	"export": "export", "download": "export", "print": "export",
}

// idParamNames are path/query token names that carry an instance identifier and
// so say nothing about which *route* this is.
var idParamNames = map[string]bool{
	"id": true, "ids": true, "uuid": true, "guid": true, "slug": true,
	"pk": true, "key": true, "ref": true,
}

// noiseTokens never contribute to resource or action.
var noiseTokens = map[string]bool{
	"api": true, "www": true, "app": true, "public": true,
	"yes": true, "no": true, "true": true, "false": true, "1": true, "0": true,
}

var (
	rePlaceholder = regexp.MustCompile(`^[{:<].*[}>]?$|^\{.*\}$|^:.+$`)
	reNumeric     = regexp.MustCompile(`^\d+$`)
	reUUID        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reHexID       = regexp.MustCompile(`^[0-9a-f]{16,}$`)
	reAPIVersion  = regexp.MustCompile(`^v\d+$`)
	reWordSplit   = regexp.MustCompile(`[_\-.]+`)
	reCamel       = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// MatchLevel describes how confident we are that two URLs are the same route.
type MatchLevel string

const (
	MatchNone       MatchLevel = "none"       // unrelated
	MatchRelated    MatchLevel = "related"    // same resource, different action (informational)
	MatchEquivalent MatchLevel = "equivalent" // same host+resource+action — a duplicate
	MatchExact      MatchLevel = "exact"      // identical canonical URL string
)

// Fingerprint is the normalized identity of a URL.
type Fingerprint struct {
	Host          string
	Resource      []string
	Action        string
	Key           string
	NormalizedURL string
}

// Canonicalize reduces a raw URL to its Fingerprint. Forgiving about input:
// scheme optional, trailing slashes, query params, placeholder styles,
// snake/kebab/camel casing.
func Canonicalize(raw string) Fingerprint {
	raw = strings.TrimSpace(raw)

	parseTarget := raw
	if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "//") {
		parseTarget = "//" + raw
	}

	u, err := url.Parse(parseTarget)
	host, path, rawQuery := "", raw, ""
	if err == nil {
		host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		path = u.Path
		rawQuery = u.RawQuery
	}

	var resource []string
	actions := map[string]bool{}

	classify := func(tok string) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" || noiseTokens[tok] || reAPIVersion.MatchString(tok) {
			return
		}
		if isIDToken(tok) {
			return
		}
		if canon, ok := actionSynonyms[tok]; ok {
			actions[canon] = true
			return
		}
		resource = append(resource, tok)
	}

	for _, seg := range strings.Split(path, "/") {
		if seg == "" {
			continue
		}
		if isIDToken(seg) { // catch {id} before reWordSplit shreds it
			continue
		}
		for _, sub := range splitSegment(seg) {
			classify(sub)
		}
	}

	if rawQuery != "" {
		if vals, err := url.ParseQuery(rawQuery); err == nil {
			keys := make([]string, 0, len(vals))
			for k := range vals {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if idParamNames[strings.ToLower(k)] {
					continue
				}
				classify(k)
				for _, v := range vals[k] {
					classify(v)
				}
			}
		}
	}

	resource = dedupe(resource)

	action := "view"
	if len(actions) > 0 {
		action = pickAction(actions)
	}

	fp := Fingerprint{Host: host, Resource: resource, Action: action}
	fp.Key = host + "|" + strings.Join(resource, "/") + "|" + action
	fp.NormalizedURL = renderNormalized(host, resource, action)
	return fp
}

func splitSegment(seg string) []string {
	seg = reCamel.ReplaceAllString(seg, "$1 $2")
	seg = reWordSplit.ReplaceAllString(seg, " ")
	return strings.Fields(seg)
}

func isIDToken(tok string) bool {
	if idParamNames[tok] {
		return true
	}
	return rePlaceholder.MatchString(tok) ||
		reNumeric.MatchString(tok) ||
		reUUID.MatchString(tok) ||
		reHexID.MatchString(tok)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func pickAction(set map[string]bool) string {
	for _, a := range []string{"delete", "create", "edit", "export", "view", "list"} {
		if set[a] {
			return a
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[0]
}

func renderNormalized(host string, resource []string, action string) string {
	b := strings.Builder{}
	b.WriteString(host)
	for _, r := range resource {
		b.WriteString("/")
		b.WriteString(r)
	}
	b.WriteString("#")
	b.WriteString(action)
	return b.String()
}

// Compare tells the caller how strongly two fingerprints relate — this drives
// the "you already saved this" UX.
func (fp Fingerprint) Compare(other Fingerprint) MatchLevel {
	if fp.NormalizedURL == other.NormalizedURL {
		return MatchExact
	}
	sameHost := fp.Host == other.Host
	sameResource := strings.Join(fp.Resource, "/") == strings.Join(other.Resource, "/")
	switch {
	case sameHost && sameResource && fp.Action == other.Action:
		return MatchEquivalent
	case sameHost && sameResource:
		return MatchRelated
	default:
		return MatchNone
	}
}
