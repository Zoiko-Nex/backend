package connector

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Connector-type vocabulary (issue #67: FIXED_BROADBAND).
//
// connector_type is validated twice: by connectorTypes here and by the
// connectors_connector_type_check constraint in the database. A value one
// accepts and the other refuses fails at insert time, after validation has
// already said yes, so the two lists are checked against each other below.

func register(connType, authType string) error {
	_, err := (&Connector{}).Register("conn-1", "tenant-a", "", "", "BT Wholesale", connType,
		"bt-wholesale", authType, "zoikonex/tenants/t/connectors/c/production")
	return err
}

func TestFixedBroadbandRegistersWithEveryAuthType(t *testing.T) {
	for _, auth := range AuthTypes() {
		t.Run(auth, func(t *testing.T) {
			c := &Connector{}
			ev, err := c.Register("conn-1", "tenant-a", "", "", "BT Wholesale", "FIXED_BROADBAND",
				"bt-wholesale", auth, "zoikonex/tenants/t/connectors/c/production")
			if err != nil {
				t.Fatalf("FIXED_BROADBAND with %s refused: %v", auth, err)
			}
			if c.ConnectorType != "FIXED_BROADBAND" || c.Status != StatusDraft {
				t.Errorf("registered as %s/%s, want FIXED_BROADBAND/DRAFT", c.ConnectorType, c.Status)
			}
			if ev == nil || ev.EventType == "" {
				t.Error("registration produced no event")
			}
		})
	}
}

func TestExistingMobileTypesStillRegister(t *testing.T) {
	// Nexus (T-Mobile) and Transatel are MVNE_PLATFORM; eSIM RSP is unchanged.
	for _, ct := range []string{"MVNE_PLATFORM", "ESIM_RSP"} {
		if err := register(ct, "JWT_PASSWORD_GRANT"); err != nil {
			t.Errorf("%s refused: %v", ct, err)
		}
	}
}

func TestUnknownConnectorTypesAreRejected(t *testing.T) {
	for _, ct := range []string{
		"", "FIXED", "BROADBAND", "fixed_broadband", " FIXED_BROADBAND", "FIXED_BROADBAND ",
		"FIXED-BROADBAND", "TRANSATEL", "BT_WHOLESALE", "MVNO",
	} {
		if err := register(ct, "API_KEY"); !errors.Is(err, ErrInvalidConnectorType) {
			t.Errorf("connector_type %q: err = %v, want ErrInvalidConnectorType", ct, err)
		}
	}
}

func TestAuthTypesAreExactlyTheKnownOnes(t *testing.T) {
	// SSH_PASSWORD added by migration 000036 (SFTP file connectors).
	want := []string{"API_KEY", "HMAC", "JWT_PASSWORD_GRANT", "MTLS", "OAUTH2_CLIENT_CREDENTIALS", "SSH_PASSWORD"}
	got := AuthTypes()
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Errorf("auth types = %v, want exactly %v", got, want)
	}
	if err := register("FIXED_BROADBAND", "OAUTH2_PASSWORD"); !errors.Is(err, ErrInvalidAuthType) {
		t.Errorf("unknown auth type: err = %v, want ErrInvalidAuthType", err)
	}
}

func TestConnectorTypesAreUniqueAndCloned(t *testing.T) {
	types := ConnectorTypes()
	seen := map[string]bool{}
	for _, ct := range types {
		if seen[ct] {
			t.Errorf("%s listed twice", ct)
		}
		seen[ct] = true
	}
	if !seen["FIXED_BROADBAND"] || !seen["MVNE_PLATFORM"] {
		t.Errorf("vocabulary %v is missing FIXED_BROADBAND or MVNE_PLATFORM", types)
	}
	types[0] = "MUTATED"
	if ConnectorTypes()[0] == "MUTATED" {
		t.Error("ConnectorTypes exposes the package slice")
	}
}

// ─── Go list ↔ database constraint ──────────────────────────────────────────

var (
	addTypeCheck = regexp.MustCompile(`(?s)ADD CONSTRAINT connectors_connector_type_check\s+CHECK \(connector_type IN \((.*?)\)\);`)
	quoted       = regexp.MustCompile(`'([A-Z_]+)'`)
	sqlComment   = regexp.MustCompile(`--[^\n]*`)
)

// typeCheckValues returns the connector types the given migration's
// connectors_connector_type_check accepts, or nil if it does not set one.
func typeCheckValues(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := addTypeCheck.FindStringSubmatch(string(raw))
	if m == nil {
		return nil
	}
	var out []string
	for _, v := range quoted.FindAllStringSubmatch(sqlComment.ReplaceAllString(m[1], ""), -1) {
		out = append(out, v[1])
	}
	sort.Strings(out)
	return out
}

func migrationsDir() string { return filepath.Join("..", "..", "..", "migrations") }

func TestGoConnectorTypesMatchTheLatestDatabaseConstraint(t *testing.T) {
	ups, err := filepath.Glob(filepath.Join(migrationsDir(), "*.up.sql"))
	if err != nil || len(ups) == 0 {
		t.Fatalf("no up migrations found: %v", err)
	}
	sort.Strings(ups)
	var latest string
	var values []string
	for _, f := range ups {
		if v := typeCheckValues(t, f); v != nil {
			latest, values = f, v
		}
	}
	if latest == "" {
		t.Fatal("no migration sets connectors_connector_type_check")
	}
	if !strings.HasPrefix(filepath.Base(latest), "000036_") {
		t.Errorf("latest constraint is in %s; update this test if a newer migration replaces 000036", filepath.Base(latest))
	}
	goTypes := ConnectorTypes()
	sort.Strings(goTypes)
	if !slices.Equal(goTypes, values) {
		t.Errorf("Go connectorTypes %v != %s constraint %v", goTypes, filepath.Base(latest), values)
	}
}

func TestRollbackOf000027RestoresExactly000019sConstraint(t *testing.T) {
	down := typeCheckValues(t, filepath.Join(migrationsDir(), "000027_fixed_broadband_connector_type.down.sql"))
	prior := typeCheckValues(t, filepath.Join(migrationsDir(), "000019_mvne_connector_and_per_tenant_credentials.up.sql"))
	if prior == nil || !slices.Equal(down, prior) {
		t.Errorf("000027 down restores %v, want 000019's %v", down, prior)
	}
	if slices.Contains(down, "FIXED_BROADBAND") {
		t.Error("rollback still accepts FIXED_BROADBAND")
	}
}

func TestRollbackOf000027IsGuardedAgainstExistingRows(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(migrationsDir(), "000027_fixed_broadband_connector_type.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	guard := strings.Index(sql, "RAISE EXCEPTION")
	drop := strings.Index(sql, "DROP CONSTRAINT")
	if guard < 0 || drop < 0 || guard > drop {
		t.Fatal("the FIXED_BROADBAND guard must run before the constraint is dropped")
	}
	if !strings.Contains(sql, "WHERE connector_type = 'FIXED_BROADBAND';") {
		t.Error("the guard must count FIXED_BROADBAND connectors in every status")
	}
	if strings.Contains(sql, "UPDATE integration.connectors") {
		t.Error("the rollback must refuse, not remap, FIXED_BROADBAND connectors")
	}
}

func TestRollbackOf000036RestoresExactly000027sConstraintAndIsGuarded(t *testing.T) {
	down := typeCheckValues(t, filepath.Join(migrationsDir(), "000036_sftp_file_connector.down.sql"))
	prior := typeCheckValues(t, filepath.Join(migrationsDir(), "000027_fixed_broadband_connector_type.up.sql"))
	if prior == nil || !slices.Equal(down, prior) {
		t.Errorf("000036 down restores %v, want 000027's %v", down, prior)
	}
	raw, err := os.ReadFile(filepath.Join(migrationsDir(), "000036_sftp_file_connector.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	if g, d := strings.Index(sql, "RAISE EXCEPTION"), strings.Index(sql, "DROP CONSTRAINT"); g < 0 || d < 0 || g > d {
		t.Fatal("the MFT_SFTP guard must run before any constraint is dropped")
	}
}

func TestOnlyAnSFTPConnectorTakesAnSFTPAddress(t *testing.T) {
	mk := func(ct, at string) *Connector {
		c := &Connector{}
		if _, err := c.Register("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "", "us-east-1",
			"n", ct, "p", at, "v"); err != nil {
			t.Fatalf("register %s: %v", ct, err)
		}
		return c
	}
	if err := mk("MFT_SFTP", "SSH_PASSWORD").ApplyCallableConfig("sftp://cdr.example.test:10022", "", "", "", 0, 0, nil); err != nil {
		t.Fatalf("SFTP connector refused its sftp address: %v", err)
	}
	if err := mk("MFT_SFTP", "SSH_PASSWORD").ApplyCallableConfig("https://cdr.example.test", "", "", "", 0, 0, nil); !errors.Is(err, ErrInvalidBaseURL) {
		t.Fatalf("SFTP connector took an https address: %v", err)
	}
	if err := mk("MVNE_PLATFORM", "API_KEY").ApplyCallableConfig("sftp://cdr.example.test:10022", "", "", "", 0, 0, nil); !errors.Is(err, ErrInvalidBaseURL) {
		t.Fatalf("an API connector took an sftp address: %v", err)
	}
	if err := mk("MFT_SFTP", "SSH_PASSWORD").ApplyCallableConfig("sftp://user:pw@cdr.example.test:10022", "", "", "", 0, 0, nil); !errors.Is(err, ErrInvalidBaseURL) {
		t.Fatal("a login embedded in an sftp address must be refused")
	}
}
