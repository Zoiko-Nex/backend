package authorization

import "testing"

// The four URLs from the requirement must all fold to the same key.
func TestExampleURLsAreEquivalent(t *testing.T) {
	urls := []string{
		"mysite.com/products/{id}?edit=yes",
		"mysite.com/products_edit/id",
		"mysite.com/products/{id}/edit",
		"mysite.com/products/edit/{id}",
	}
	base := Canonicalize(urls[0])
	t.Logf("canonical key = %q", base.Key)
	if base.Key != "mysite.com|products|edit" {
		t.Fatalf("unexpected key: %q", base.Key)
	}
	for _, u := range urls[1:] {
		fp := Canonicalize(u)
		if got := base.Compare(fp); got != MatchExact && got != MatchEquivalent {
			t.Errorf("%s -> key %q, expected equivalent to %q (got %s)",
				u, fp.Key, base.Key, got)
		}
	}
}

func TestDistinctRoutesDoNotCollide(t *testing.T) {
	cases := []struct {
		a, b string
		want MatchLevel
	}{
		// different action on same resource → related, not duplicate
		{"mysite.com/products/{id}/edit", "mysite.com/products/{id}/delete", MatchRelated},
		{"mysite.com/products/{id}/edit", "mysite.com/products", MatchRelated}, // edit vs list(default view here)
		// different resource → unrelated
		{"mysite.com/products/{id}/edit", "mysite.com/orders/{id}/edit", MatchNone},
		// different host → unrelated even if same route
		{"mysite.com/products/{id}/edit", "othersite.com/products/{id}/edit", MatchNone},
		// sub-resource must not be swallowed as an id
		{"mysite.com/products/edit", "mysite.com/products/edit-history", MatchNone},
	}
	for _, c := range cases {
		got := Canonicalize(c.a).Compare(Canonicalize(c.b))
		if got != c.want {
			t.Errorf("Compare(%q,%q)=%s want %s\n  a=%q\n  b=%q",
				c.a, c.b, got, c.want,
				Canonicalize(c.a).Key, Canonicalize(c.b).Key)
		}
	}
}

func TestBareResourceDefaultsToView(t *testing.T) {
	fp := Canonicalize("mysite.com/products/{id}")
	if fp.Action != "view" {
		t.Errorf("expected default action view, got %q (key %q)", fp.Action, fp.Key)
	}
}

func TestVariousIDShapesStripped(t *testing.T) {
	ids := []string{
		"mysite.com/products/42/edit",
		"mysite.com/products/:id/edit",
		"mysite.com/products/{productId}/edit",
		"mysite.com/products/550e8400-e29b-41d4-a716-446655440000/edit",
		"mysite.com/products/edit?id=42",
	}
	want := "mysite.com|products|edit"
	for _, u := range ids {
		if got := Canonicalize(u).Key; got != want {
			t.Errorf("%s -> %q, want %q", u, got, want)
		}
	}
}

func TestSchemeAndTrailingSlashIgnored(t *testing.T) {
	a := Canonicalize("https://mysite.com/products/{id}/edit/")
	b := Canonicalize("mysite.com/products/{id}/edit")
	if a.Compare(b) != MatchEquivalent && a.Compare(b) != MatchExact {
		t.Errorf("scheme/slash should not matter: %q vs %q", a.Key, b.Key)
	}
}

func TestApplyFingerprintPopulatesEntity(t *testing.T) {
	b := &RouteRoleBinding{TenantID: "t1", RoleID: "r1", RawURL: "mysite.com/products_edit/id"}
	b.ApplyFingerprint()
	if b.CanonicalKey != "mysite.com|products|edit" {
		t.Fatalf("key=%q", b.CanonicalKey)
	}
	if b.ResourcePath != "products" || b.Action != "edit" {
		t.Fatalf("resource=%q action=%q", b.ResourcePath, b.Action)
	}
}
