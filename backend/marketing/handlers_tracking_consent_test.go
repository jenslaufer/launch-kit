package marketing

import (
	"net/http"
	"testing"
)

func TestAdminCampaignStats_IncludeTrackingConsented(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	camp := consentCampaign(t, env.store, []string{"sent", "sent", "sent", "sent"}, map[int]bool{1: true, 3: true})

	resp := doReq(t, env, "GET", "/admin/campaigns/"+camp+"/stats", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats: status = %d", resp.StatusCode)
	}
	stats := readJSON(t, resp)
	if got, ok := stats["tracking_consented"].(float64); !ok || got != 2 {
		t.Errorf("stats tracking_consented = %v, want 2", stats["tracking_consented"])
	}

	resp = doReq(t, env, "GET", "/admin/campaigns", tok, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: status = %d", resp.StatusCode)
	}
	camps := readJSONArray(t, resp)
	if len(camps) != 1 {
		t.Fatalf("got %d campaigns, want 1", len(camps))
	}
	first := camps[0].(map[string]any)
	if got, ok := first["tracking_consented"].(float64); !ok || got != 2 {
		t.Errorf("list tracking_consented = %v, want 2", first["tracking_consented"])
	}
}

// Opens go through the real consent gate, so the stats rate (opened over
// tracking_consented) uses the same rule on both sides.
func TestAdminCampaignStats_OpensOnlyFromConsentingRecipients(t *testing.T) {
	env := newHandlerEnv(t)
	tok := adminToken(t, env)
	consented := map[int]bool{0: true, 1: true}
	camp := consentCampaign(t, env.store, []string{"sent", "sent", "sent", "sent"}, consented)

	recipients, err := env.store.GetCampaignRecipients(camp)
	if err != nil {
		t.Fatal(err)
	}
	// Open one consenting and one non-consenting recipient.
	var opened []string
	for _, r := range recipients {
		consent, _ := env.store.GetContactProperty(r.ContactID, "tracking_consent")
		if (consent == "true" && len(opened) == 0) || (consent == "" && len(opened) == 1) {
			opened = append(opened, r.ID)
		}
	}
	if len(opened) != 2 {
		t.Fatalf("picked %d recipients to open, want 2", len(opened))
	}
	for _, id := range opened {
		resp := doReq(t, env, "GET", "/track/"+id, "", "")
		resp.Body.Close()
	}

	resp := doReq(t, env, "GET", "/admin/campaigns/"+camp+"/stats", tok, "")
	stats := readJSON(t, resp)
	if stats["opened"] != float64(1) || stats["tracking_consented"] != float64(2) {
		t.Errorf("opened = %v, tracking_consented = %v; want 1 and 2", stats["opened"], stats["tracking_consented"])
	}
}
