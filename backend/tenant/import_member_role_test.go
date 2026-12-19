package tenant_test

import (
	"testing"

	"github.com/jenslaufer/launch-kit/tenant"
)

// The legacy role "member" is stored as "user", also for a user imported
// without a password.
func TestImport_LegacyMemberRoleStoredAsUser(t *testing.T) {
	env := newExportEnv(t)
	result, err := tenant.ImportTenantConfig(env.tenantStore, env.iamStore, env.mktStore, tenant.ImportConfig{
		Slug:  "member-role",
		Name:  "Member Role",
		Users: []tenant.UserConfig{{Email: "member@example.com", Name: "Member", Role: "member"}},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	u, err := env.iamStore.ForTenant(result.TenantID).GetUserByEmail("member@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if u.Role != "user" {
		t.Errorf("role = %q, want user", u.Role)
	}
}
