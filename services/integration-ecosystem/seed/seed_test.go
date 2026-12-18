package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

const acmeTenant = "1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d"

// Zoiko Mobile USA and DriverX Mobile hold separate T-Mobile partner accounts.
// The development seed must keep each Nexus connector, its connection and its
// credential path inside its own tenant, and both tenants must exist in the
// identity-tenancy seed.
func TestNexusConnectorsAreSeededInSeparateTenants(t *testing.T) {
	seed := readSeed(t, "seed.sql")

	// connector_id, tenant_id, brand_id, … vault_credential_path …
	connRow := regexp.MustCompile(`\('(c1000000-[0-9a-f-]+)',\s*'([0-9a-f-]+)',\s*'([0-9a-f-]+)',[^;]*?'nexus',[^;]*?'(zoikonex/[^']+|secret/[^']+)'`)
	rows := connRow.FindAllStringSubmatch(seed, -1)
	if len(rows) != 2 {
		t.Fatalf("expected two Nexus connectors in the seed, found %d", len(rows))
	}
	tenants := map[string]string{}
	brands := map[string]bool{}
	for _, r := range rows {
		connector, tenant, brand, vault := r[1], r[2], r[3], r[4]
		if tenant == acmeTenant {
			t.Errorf("Nexus connector %s is seeded in the Acme demo tenant", connector)
		}
		if other, dup := tenants[tenant]; dup {
			t.Errorf("Nexus connectors %s and %s share tenant %s", other, connector, tenant)
		}
		tenants[tenant] = connector
		if brands[brand] {
			t.Errorf("Nexus connectors share brand %s", brand)
		}
		brands[brand] = true
		if want := domcred.VaultPathFor("zoikonex", tenant, connector, "SANDBOX"); vault != want {
			t.Errorf("connector %s credential path %q, want the tenant's own %q", connector, vault, want)
		}
	}

	// Each connection belongs to its connector's tenant.
	connection := regexp.MustCompile(`\('e1000000-[0-9a-f-]+',\s*'(c1000000-[0-9a-f-]+)',\s*'([0-9a-f-]+)'`)
	conns := connection.FindAllStringSubmatch(seed, -1)
	if len(conns) != len(rows) {
		t.Fatalf("expected one connection per Nexus connector, found %d", len(conns))
	}
	for _, c := range conns {
		if tenants[c[2]] != c[1] {
			t.Errorf("connection for connector %s is in tenant %s, not the connector's", c[1], c[2])
		}
	}

	identity := readSeed(t, "../../identity-tenancy/seed/seed.sql")
	for tenant := range tenants {
		if !strings.Contains(identity, "('"+tenant+"', '") {
			t.Errorf("tenant %s is not seeded by identity-tenancy", tenant)
		}
	}
	for brand := range brands {
		if !strings.Contains(identity, "('"+brand+"', '") {
			t.Errorf("brand %s is not seeded by identity-tenancy", brand)
		}
	}
}

func readSeed(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}
