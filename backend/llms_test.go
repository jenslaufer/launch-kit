package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMSTxtServed(t *testing.T) {
	rec := httptest.NewRecorder()
	llmsHandler("https://auth.example.com/")(rec, httptest.NewRequest("GET", "/llms.txt", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"https://auth.example.com/platform/openapi.yaml", "tree/main/skills/", "client_credentials", "can_use_admin_api"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
	if strings.Contains(body, "@ISSUER@") {
		t.Error("placeholder left in body")
	}
}

func TestLLMSTxtUsesIssuerNotHost(t *testing.T) {
	req := httptest.NewRequest("GET", "/llms.txt", nil)
	req.Host = "evil.test"
	rec := httptest.NewRecorder()
	llmsHandler("https://auth.example.com")(rec, req)
	if strings.Contains(rec.Body.String(), "evil.test") {
		t.Error("body echoes the request Host")
	}
}

func TestLLMSTxtMethodNotAllowed(t *testing.T) {
	rec := httptest.NewRecorder()
	llmsHandler("https://auth.example.com")(rec, httptest.NewRequest("POST", "/llms.txt", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if a := rec.Header().Get("Allow"); a != "GET, HEAD" {
		t.Errorf("Allow = %q", a)
	}
}
