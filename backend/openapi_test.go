package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"gopkg.in/yaml.v3"
)

// #472: every route the server answers is listed here with its methods,
// including the sub-routes the …ByID handlers dispatch by string parsing.
// TestRouteTableMatchesMain ties the table to backend/main.go,
// TestOpenAPICoversEveryRoute ties it to openapi.yaml. A new route needs an
// entry in both places.
var routeTable = map[string][]string{
	// IAM, mounted at /t/{slug}/auth
	"/t/{slug}/auth/register":                         {"GET", "POST"},
	"/t/{slug}/auth/login":                            {"POST"},
	"/t/{slug}/auth/authorize":                        {"GET", "POST"},
	"/t/{slug}/auth/logout":                           {"GET", "POST"},
	"/t/{slug}/auth/token":                            {"POST"},
	"/t/{slug}/auth/userinfo":                         {"GET"},
	"/t/{slug}/auth/jwks":                             {"GET"},
	"/t/{slug}/auth/.well-known/openid-configuration": {"GET"},
	"/t/{slug}/auth/revoke":                           {"POST"},
	"/t/{slug}/auth/clients":                          {"POST"},
	"/t/{slug}/auth/password":                         {"POST"},
	"/t/{slug}/auth/admin/users":                      {"GET"},
	"/t/{slug}/auth/admin/users/{id}":                 {"GET", "PUT", "DELETE"},
	"/t/{slug}/auth/admin/clients":                    {"GET"},
	"/t/{slug}/auth/admin/clients/{id}":               {"GET", "PUT", "DELETE"},
	"/t/{slug}/auth/admin/clients/{id}/secret":        {"POST"},
	"/t/{slug}/auth/admin/clients/{id}/capabilities":  {"PUT"},
	"/t/{slug}/auth/activate/{token}":                 {"GET", "POST"},
	"/t/{slug}/auth/forgot-password":                  {"GET", "POST"},
	"/t/{slug}/auth/reset-password/{token}":           {"GET", "POST"},
	"/t/{slug}/auth/verify-email/{token}":             {"GET", "POST"},
	"/t/{slug}/auth/two-factor":                       {"GET", "POST"},
	"/t/{slug}/auth/api-keys":                         {"GET", "POST"},
	"/t/{slug}/auth/introspect":                       {"POST"},
	"/t/{slug}/auth/admin/branding":                   {"GET", "PUT"},
	"/t/{slug}/auth/admin/branding/logo":              {"PUT", "DELETE"},
	"/t/{slug}/auth/admin/branding/parse-theme":       {"POST"},
	"/t/{slug}/auth/admin/branding/preview":           {"POST"},
	"/t/{slug}/auth/theme.css":                        {"GET"},
	"/t/{slug}/auth/logo":                             {"GET"},
	"/t/{slug}/auth/google/start":                     {"GET"},
	"/auth/google/callback":                           {"GET"},

	// Marketing, mounted at /t/{slug}/marketing
	"/t/{slug}/marketing/admin/contacts/import":                    {"POST"},
	"/t/{slug}/marketing/admin/contacts":                           {"GET", "POST"},
	"/t/{slug}/marketing/admin/contacts/{id}":                      {"GET", "PUT", "DELETE"},
	"/t/{slug}/marketing/admin/segments":                           {"GET", "POST"},
	"/t/{slug}/marketing/admin/segments/{id}":                      {"GET", "PUT", "DELETE"},
	"/t/{slug}/marketing/admin/segments/{id}/contacts":             {"POST"},
	"/t/{slug}/marketing/admin/segments/{id}/contacts/{contactId}": {"DELETE"},
	"/t/{slug}/marketing/admin/campaigns":                          {"GET", "POST"},
	"/t/{slug}/marketing/admin/campaigns/{id}":                     {"GET", "PUT", "DELETE"},
	"/t/{slug}/marketing/admin/campaigns/{id}/send":                {"POST"},
	"/t/{slug}/marketing/admin/campaigns/{id}/stats":               {"GET"},
	"/t/{slug}/marketing/admin/attachments":                        {"GET", "POST"},
	"/t/{slug}/marketing/admin/attachments/{id}":                   {"DELETE"},
	"/t/{slug}/marketing/admin/mails":                              {"GET", "POST"},
	"/t/{slug}/marketing/admin/mails/{id}":                         {"GET", "PUT", "DELETE"},
	"/t/{slug}/marketing/admin/flows":                              {"GET", "POST"},
	"/t/{slug}/marketing/admin/flows/{id}":                         {"GET", "PUT", "DELETE"},
	"/t/{slug}/marketing/admin/flows/{id}/activate":                {"POST"},
	"/t/{slug}/marketing/admin/flows/{id}/pause":                   {"POST"},
	"/t/{slug}/marketing/admin/flows/{id}/enrollments":             {"GET"},
	"/t/{slug}/marketing/admin/notifications":                      {"GET"},
	"/t/{slug}/marketing/track/{recipientId}":                      {"GET"},
	"/t/{slug}/marketing/px/{contactId}/{mailSlug}":                {"GET"},
	"/t/{slug}/marketing/click/{contactId}/{mailSlug}":             {"GET"},
	"/t/{slug}/marketing/unsubscribe/{token}":                      {"GET", "POST"},
	"/t/{slug}/marketing/confirm/{token}":                          {"GET", "POST"},
	"/t/{slug}/marketing/events":                                   {"POST"},
	"/t/{slug}/marketing/public/lead-capture":                      {"POST", "OPTIONS"},
	"/t/{slug}/marketing/public/confirm":                           {"POST", "OPTIONS"},
	"/t/{slug}/marketing/admin/debug/sent-mails":                   {"GET", "DELETE"},
	"/t/{slug}/marketing/admin/debug/flow-tick":                    {"POST"},

	// Agent entry point, served at the root
	"/llms.txt": {"GET"},

	// Platform, mounted at /platform
	"/platform/health":                     {"GET"},
	"/platform/openapi.yaml":               {"GET"},
	"/platform/assets/auth.css":            {"GET"},
	"/platform/assets/auth.js":             {"GET"},
	"/platform/assets/fonts/{file}":        {"GET"},
	"/platform/admin/tenants":              {"GET", "POST"},
	"/platform/admin/tenants/import":       {"POST"},
	"/platform/admin/tenants/import-batch": {"POST"},
	"/platform/admin/tenants/{id}":         {"GET", "PUT", "DELETE"},
	"/platform/admin/tenants/{id}/export":  {"GET"},
	"/platform/admin/suppressions":         {"GET", "POST"},
	"/platform/admin/suppressions/{email}": {"DELETE"},
	"/platform/ses-feedback":               {"POST"},
}

var muxPrefix = map[string]string{
	"authMux":      "/t/{slug}/auth",
	"marketingMux": "/t/{slug}/marketing",
	"platformMux":  "/platform",
}

// registeredRoutes returns the full path of every mux registration in
// main.go plus the fixed root routes (Google callback, /llms.txt). A trailing "/" marks a prefix route.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	src := readRepoFile(t, "backend/main.go")
	re := regexp.MustCompile(`(authMux|marketingMux|platformMux)\.Handle(?:Func)?\(\s*([^,]+?)\s*,`)
	consts := map[string]string{"publicConfirmPath": publicConfirmPath}
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		p, err := strconv.Unquote(m[2])
		if err != nil {
			var ok bool
			if p, ok = consts[m[2]]; !ok {
				t.Fatalf("main.go registers path %s on %s; add the constant to registeredRoutes", m[2], m[1])
			}
		}
		out = append(out, muxPrefix[m[1]]+p)
	}
	if strings.Contains(src, `"/auth/google/callback"`) {
		out = append(out, "/auth/google/callback")
	}
	if strings.Contains(src, `p == "/llms.txt"`) {
		out = append(out, "/llms.txt")
	}
	if len(out) < 50 {
		t.Fatalf("found %d registrations in main.go, want at least 50 — did the pattern change?", len(out))
	}
	return out
}

// covers reports whether registration reg serves table path p.
func covers(reg, p string) bool {
	if strings.HasSuffix(reg, "/") {
		return strings.HasPrefix(p, reg) && len(p) > len(reg)
	}
	return p == reg
}

func TestRouteTableMatchesMain(t *testing.T) {
	regs := registeredRoutes(t)
	for _, reg := range regs {
		found := false
		for p := range routeTable {
			if covers(reg, p) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("main.go registers %s but routeTable in openapi_test.go has no entry for it", reg)
		}
	}
	for p := range routeTable {
		found := false
		for _, reg := range regs {
			if covers(reg, p) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("routeTable lists %s, which no registration in main.go serves", p)
		}
	}
}

var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func specOperations(t *testing.T) map[string]bool {
	t.Helper()
	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(openAPISpec, &doc); err != nil {
		t.Fatalf("openapi.yaml: %v", err)
	}
	ops := map[string]bool{}
	for p, item := range doc.Paths {
		for _, m := range httpMethods {
			if _, ok := item[m]; ok {
				ops[strings.ToUpper(m)+" "+p] = true
			}
		}
	}
	return ops
}

func TestOpenAPICoversEveryRoute(t *testing.T) {
	ops := specOperations(t)
	want := map[string]bool{}
	for p, methods := range routeTable {
		for _, m := range methods {
			want[m+" "+p] = true
		}
	}
	var missing, extra []string
	for op := range want {
		if !ops[op] {
			missing = append(missing, op)
		}
	}
	for op := range ops {
		if !want[op] {
			extra = append(extra, op)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	for _, op := range missing {
		t.Errorf("openapi.yaml lacks %s", op)
	}
	for _, op := range extra {
		t.Errorf("openapi.yaml describes %s, which routeTable does not list", op)
	}
}

// The lint step: the spec must be a valid OpenAPI 3.1 document.
func TestOpenAPIDocumentValid(t *testing.T) {
	doc, err := libopenapi.NewDocument(openAPISpec)
	if err != nil {
		t.Fatalf("openapi.yaml does not parse: %v", err)
	}
	if v := doc.GetVersion(); !strings.HasPrefix(v, "3.1") {
		t.Errorf("openapi version = %q, want 3.1.x", v)
	}
	v, errs := validator.NewValidator(doc)
	if len(errs) > 0 {
		t.Fatalf("build validator: %v", errs)
	}
	ok, verrs := v.ValidateDocument()
	if !ok {
		for _, e := range verrs {
			t.Errorf("openapi.yaml: %s", e.Message)
			for _, se := range e.SchemaValidationErrors {
				t.Errorf("  line %d %s: %s", se.Line, se.FieldPath, se.Reason)
			}
		}
	}
}

func TestOpenAPIServed(t *testing.T) {
	rec := httptest.NewRecorder()
	serveOpenAPI(rec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/yaml") {
		t.Errorf("Content-Type = %q, want application/yaml", ct)
	}
	if rec.Body.String() != string(openAPISpec) {
		t.Error("body differs from the embedded spec")
	}

	rec = httptest.NewRecorder()
	serveOpenAPI(rec, httptest.NewRequest(http.MethodPost, "/openapi.yaml", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", rec.Code)
	}
}
