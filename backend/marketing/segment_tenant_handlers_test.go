package marketing

import (
	"net/http"
	"testing"
)

// #260 at the HTTP layer: cross-tenant segment references must be rejected with
// a not-found status (no existence leak), and same-tenant requests still work.

// Seeds a segment owned by a DIFFERENT tenant sharing the same DB.
func foreignSegmentID(t *testing.T, env *testHandlerEnv) string {
	t.Helper()
	seg, err := env.store.ForTenant("other-tenant").CreateSegment("foreign", "")
	if err != nil {
		t.Fatal(err)
	}
	return seg.ID
}

func TestAdminSegmentAddContact_CrossTenantSegment404(t *testing.T) {
	env := newHandlerEnv(t)
	token := adminToken(t, env)

	segForeign := foreignSegmentID(t, env)
	contact, err := env.store.CreateContact("local@example.com", "L", "api")
	if err != nil {
		t.Fatal(err)
	}

	body := `{"contact_id":"` + contact.ID + `"}`
	resp := doReq(t, env, "POST", "/admin/segments/"+segForeign+"/contacts", token, body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404 for cross-tenant segment", resp.StatusCode)
	}
}

func TestAdminCampaignCreate_CrossTenantSegment400(t *testing.T) {
	env := newHandlerEnv(t)
	token := adminToken(t, env)

	segForeign := foreignSegmentID(t, env)
	mail, err := env.store.CreateMail("m", "Subj", "<p>hi</p>", "N", "n@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"mail_id":"` + mail.ID + `","segment_ids":["` + segForeign + `"]}`
	resp := doReq(t, env, "POST", "/admin/campaigns", token, body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for cross-tenant segment (body reference, #471)", resp.StatusCode)
	}
}

func TestAdminCampaignUpdate_CrossTenantSegment400(t *testing.T) {
	env := newHandlerEnv(t)
	token := adminToken(t, env)

	segForeign := foreignSegmentID(t, env)
	localSeg, _ := env.store.CreateSegment("local-seg", "")
	mail, _ := env.store.CreateMail("m", "Subj", "<p>hi</p>", "N", "n@example.com", nil)
	camp, err := env.store.CreateCampaign(mail.ID, []string{localSeg.ID})
	if err != nil {
		t.Fatal(err)
	}

	body := `{"segment_ids":["` + segForeign + `"]}`
	resp := doReq(t, env, "PUT", "/admin/campaigns/"+camp.ID, token, body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 for cross-tenant segment (body reference, #471)", resp.StatusCode)
	}
}

// Same-tenant campaign create with a valid own segment still succeeds.
func TestAdminCampaignCreate_SameTenantSegmentOK(t *testing.T) {
	env := newHandlerEnv(t)
	token := adminToken(t, env)

	localSeg, _ := env.store.CreateSegment("local-seg", "")
	mail, _ := env.store.CreateMail("m", "Subj", "<p>hi</p>", "N", "n@example.com", nil)

	body := `{"mail_id":"` + mail.ID + `","segment_ids":["` + localSeg.ID + `"]}`
	resp := doReq(t, env, "POST", "/admin/campaigns", token, body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d, want 201 for same-tenant segment", resp.StatusCode)
	}
}
