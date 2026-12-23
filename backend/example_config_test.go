package main

// example_config_test.go keeps the demo app runnable as documented (#436):
// `cd example && cp .env.example .env && docker compose up` must start without
// editing a value, so the env file and the seeded tenant have to agree.

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/tenant"
)

func readExampleEnv(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open("../example/.env.example")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	env := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			env[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return env
}

func TestExampleEnv_RunsWithoutEdits(t *testing.T) {
	env := readExampleEnv(t)
	if env["DEV_MODE"] != "1" {
		t.Errorf("example/.env.example: DEV_MODE = %q, want 1 (the demo ships no generated keys)", env["DEV_MODE"])
	}
	if env["ADMIN_PASSWORD"] == "" {
		t.Error("example/.env.example: ADMIN_PASSWORD is empty; the demo needs a fixed value")
	}
}

func TestExampleEnv_ClientSecretMatchesSeededTenant(t *testing.T) {
	raw, err := os.ReadFile("../example/tenant-demo.json")
	if err != nil {
		t.Fatal(err)
	}
	var tenants []struct {
		Clients []struct {
			ClientID string `json:"client_id"`
			Secret   string `json:"secret"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(raw, &tenants); err != nil {
		t.Fatal(err)
	}
	env := readExampleEnv(t)
	id := env["OIDC_CLIENT_ID"]
	for _, tn := range tenants {
		for _, c := range tn.Clients {
			if c.ClientID == id {
				if c.Secret != env["OIDC_CLIENT_SECRET"] {
					t.Errorf("OIDC_CLIENT_SECRET in example/.env.example does not match the secret of %q in example/tenant-demo.json", id)
				}
				return
			}
		}
	}
	t.Errorf("client %q from example/.env.example is not seeded in example/tenant-demo.json", id)
}

// The demo runs with DEV_MODE=1 and public passwords, so its published ports
// must stay on the loopback interface.
func TestExampleCompose_PortsBindLoopback(t *testing.T) {
	raw, err := os.ReadFile("../example/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	inPorts, n := false, 0
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "ports:" {
			inPorts = true
			continue
		}
		if !inPorts {
			continue
		}
		if !strings.HasPrefix(trimmed, "- ") {
			inPorts = false
			continue
		}
		n++
		if !strings.HasPrefix(strings.Trim(strings.TrimPrefix(trimmed, "- "), `"'`), "127.0.0.1:") {
			t.Errorf("example/docker-compose.yml publishes %s on all interfaces; bind it to 127.0.0.1", trimmed)
		}
	}
	if n == 0 {
		t.Fatal("example/docker-compose.yml: no published ports found")
	}
}

// The demo's admin password is on the weak-default blocklist; only DEV_MODE=1
// lets the demo start with it.
func TestExampleEnv_StartsUnderStartupGuard(t *testing.T) {
	env := readExampleEnv(t)
	cfg := startupConfig{CORSOrigins: env["CORS_ORIGINS"], AdminPassword: env["ADMIN_PASSWORD"], DevMode: env["DEV_MODE"] != ""}
	if err := validateStartupConfig(cfg); err != nil {
		t.Errorf("example env fails the startup guard: %v", err)
	}
	if !isInsecureAdminPassword(env["ADMIN_PASSWORD"]) {
		t.Errorf("example ADMIN_PASSWORD %q is not on the weak-default blocklist", env["ADMIN_PASSWORD"])
	}
}

// The demo stack seeds every tenant of the file at its first start; one that
// the import refuses ends the start (#36).
func TestExampleTenants_ImportOnAFreshDatabase(t *testing.T) {
	raw, err := os.ReadFile("../example/tenant-demo.json")
	if err != nil {
		t.Fatal(err)
	}
	configs, err := parseTenantConfigs(raw)
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(t.TempDir() + "/demo.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, cfg := range configs {
		if _, err := tenant.ImportTenantConfig(tenant.NewStore(db), iam.NewStore(db), marketing.NewStore(db), cfg); err != nil {
			t.Errorf("tenant %q: %v", cfg.Slug, err)
		}
	}
}
