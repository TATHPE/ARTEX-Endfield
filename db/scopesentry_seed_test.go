package db

import "testing"

// TestSeedBundledScopeSentry covers the ScopeSentry data-source seed: it fills an
// empty URL with the local default, never overwrites a URL the user set, and never
// enables the row (enabling still requires a real API key).
func TestSeedBundledScopeSentry(t *testing.T) {
	d, _, _ := testSetup(t)
	defer d.Close()

	// The row is seeded by schema.sql on every startup; make sure it exists here.
	if _, err := d.Exec(`INSERT INTO mcp_servers(name, transport, url, env, enabled)
VALUES ('ScopeSentry','http',NULL,'{"X-API-Key":""}',false)
ON CONFLICT (name) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Reset it to the shipped placeholder state (a live instance may have already
	// configured it) and restore it afterwards so other tests see a clean row.
	if _, err := d.Exec(`UPDATE mcp_servers SET url=NULL, enabled=false, env='{"X-API-Key":""}' WHERE name='ScopeSentry'`); err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`UPDATE mcp_servers SET url=NULL, enabled=false WHERE name='ScopeSentry'`)

	// 1) empty URL → the local default is filled in
	if err := d.seedBundledScopeSentry(); err != nil {
		t.Fatal(err)
	}
	var url string
	var enabled bool
	if err := d.QueryRow(`SELECT COALESCE(url,''), enabled FROM mcp_servers WHERE name='ScopeSentry'`).Scan(&url, &enabled); err != nil {
		t.Fatal(err)
	}
	if url != "http://127.0.0.1:8082/mcp" {
		t.Errorf("url = %q, want the local default", url)
	}
	if enabled {
		t.Error("the seed must not enable the row: an API key is still missing")
	}

	// 2) a user-set URL is never overwritten
	if _, err := d.Exec(`UPDATE mcp_servers SET url='http://ss.example:8082/mcp' WHERE name='ScopeSentry'`); err != nil {
		t.Fatal(err)
	}
	if err := d.seedBundledScopeSentry(); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT url FROM mcp_servers WHERE name='ScopeSentry'`).Scan(&url); err != nil {
		t.Fatal(err)
	}
	if url != "http://ss.example:8082/mcp" {
		t.Errorf("user URL was overwritten: %q", url)
	}
}
