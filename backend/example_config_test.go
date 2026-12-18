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
