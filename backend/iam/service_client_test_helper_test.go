package iam

import "testing"

// grantServiceClient stores a confidential client with the admin API grant
// under id in tenantID, so service tokens minted for it pass CheckAdmin.
func grantServiceClient(t *testing.T, store *Store, tenantID, id string) {
	t.Helper()
	c := &Client{ID: id, SecretHash: "unused", Name: id, RedirectURIs: []string{}, CanUseAdminAPI: true}
	if err := store.ForTenant(tenantID).CreateClientWithID(c); err != nil {
		t.Fatal(err)
	}
}
