package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRecoveryMiddleware_Controlled500 proves the middleware's core contract:
// a panic in the wrapped handler becomes a controlled 500 (not a dropped/empty
// response) and does not propagate out of ServeHTTP.
func TestRecoveryMiddleware_Controlled500(t *testing.T) {
	panicking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})
	handler := RecoveryMiddleware(panicking)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explode", nil)

	// A panic escaping ServeHTTP would abort the test goroutine; the fact that
	// this call returns at all proves the panic was contained.
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body == "" {
		t.Fatal("expected a non-empty 500 body, got empty (response was dropped)")
	}
}

// TestRecoveryMiddleware_ServerStaysUp proves the panic is contained, not fatal:
// a request to a panicking route returns 500 and a SUBSEQUENT request to a
// healthy route on the same server still returns 200.
func TestRecoveryMiddleware_ServerStaysUp(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/panic", func(w http.ResponseWriter, r *http.Request) {
		panic("kaboom")
	})
	mux.HandleFunc("/healthy", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	srv := httptest.NewServer(RecoveryMiddleware(mux))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/panic")
	if err != nil {
		t.Fatalf("panic route request errored: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("panic route: expected %d, got %d", http.StatusInternalServerError, resp.StatusCode)
	}

	resp2, err := http.Get(srv.URL + "/healthy")
	if err != nil {
		t.Fatalf("healthy route request errored (server went down?): %v", err)
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("healthy route: expected 200, got %d", resp2.StatusCode)
	}
	if string(body) != "ok" {
		t.Fatalf("healthy route: expected body %q, got %q", "ok", string(body))
	}
}

// TestRecoveryMiddleware_PassThrough guards against regressions: a normal 200
// handler wrapped by RecoveryMiddleware still returns 200 with its body intact.
func TestRecoveryMiddleware_PassThrough(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	})
	handler := RecoveryMiddleware(ok)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec.Body.String() != "hello" {
		t.Fatalf("expected body %q, got %q", "hello", rec.Body.String())
	}
}

// TestBarePanicHandler_NoControlled500 documents the pre-fix gap: a panicking
// handler served WITHOUT RecoveryMiddleware yields no clean 500. Go's net/http
// server recovers the per-connection goroutine but drops the response, so the
// client sees a connection error or an empty/non-200 reply — never a controlled
// 500 body. This asserts the ABSENCE of the clean 500, motivating the middleware.
// It compiles independently of RecoveryMiddleware.
func TestBarePanicHandler_NoControlled500(t *testing.T) {
	bare := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("bare boom")
	})
	srv := httptest.NewServer(bare)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		// Dropped connection — the documented failure mode. No controlled 500.
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	// If a response did come back, it must NOT be a clean 500 with a body: the
	// bare server has no recovery layer to produce one.
	if resp.StatusCode == http.StatusInternalServerError && strings.TrimSpace(string(body)) != "" {
		t.Fatalf("bare panicking handler unexpectedly produced a controlled 500 body %q — "+
			"recovery is apparently already provided elsewhere", string(body))
	}
}

// TestRecoveryMiddleware_WriteThenPanic_NoDoubleWrite exercises the double-write
// guard's skip branch: a handler that has ALREADY committed a response (status +
// partial body) and THEN panics must NOT have a second 500 overlaid on it. The
// status the client already received cannot be un-sent, so the middleware leaves
// the committed 200/partial body intact and only contains the panic. Without the
// `if !rw.wroteHeader` guard this would attempt a superfluous WriteHeader(500).
func TestRecoveryMiddleware_WriteThenPanic_NoDoubleWrite(t *testing.T) {
	writeThenPanic := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		panic("boom after commit")
	})
	handler := RecoveryMiddleware(writeThenPanic)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	// Returning at all proves the post-commit panic was contained.
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("committed response must keep its status: expected 200, got %d "+
			"(guard failed — a second WriteHeader(500) leaked through)", rec.Code)
	}
	if rec.Body.String() != "partial" {
		t.Fatalf("committed body must stay intact: expected %q, got %q "+
			"(recovery overwrote an already-sent response)", "partial", rec.Body.String())
	}
}

// TestRecoveryMiddleware_PreservesSecurityHeaders locks the load-bearing reason
// RecoveryMiddleware is wired as the OUTERMOST layer (main.go): a recovered 500
// must still carry the security headers that SecurityHeadersMiddleware set before
// the downstream panic. Composes the two exactly as production does. A future
// refactor that reorders the wrap (recovery inside security headers) or overrides
// recoveryWriter.Header() would fail here instead of silently shipping bare 500s.
func TestRecoveryMiddleware_PreservesSecurityHeaders(t *testing.T) {
	panicking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})
	handler := RecoveryMiddleware(SecurityHeadersMiddleware(panicking))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explode", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Fatalf("recovered 500 dropped %s: expected %q, got %q "+
				"(security headers must survive a recovered panic)", header, want, got)
		}
	}
}

// TestRecoveryMiddleware_RecoversRuntimePanic proves the middleware catches a
// genuine runtime panic (nil pointer dereference), not only explicit panic("...")
// with a string value — runtime.Error is the more common production case.
func TestRecoveryMiddleware_RecoversRuntimePanic(t *testing.T) {
	nilDeref := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p *int
		_ = *p // nil pointer dereference → runtime.Error panic
	})
	handler := RecoveryMiddleware(nilDeref)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/npe", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 from a recovered runtime panic, got %d", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) == "" {
		t.Fatal("expected a non-empty 500 body from a recovered runtime panic")
	}
}
