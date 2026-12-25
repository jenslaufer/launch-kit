package main

import (
	"net/http"
	"strings"
	"testing"
)

// An email longer than any address (254 bytes) matches no account, so it gets
// no account bucket: otherwise each request would pin up to 1 MB of key in
// memory for the whole TTL. The IP bucket still charges the request.
func TestRateLimitOverlongEmailGetsNoAccountBucket(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	long := strings.Repeat("a", 300) + "@example.com"
	if code := postLogin(handler, "9.9.9.9", `{"email":"`+long+`"}`).Code; code != http.StatusOK {
		t.Fatalf("got %d, want 200", code)
	}
	if n := accountEntries(rl); n != 0 {
		t.Errorf("account buckets = %d, want 0 for an overlong email", n)
	}
	if !hasEntry(rl, "9.9.9.9|/login") {
		t.Error("the IP bucket was not charged")
	}
}

// A real address of the maximum length still gets its account bucket.
func TestRateLimitMaxLengthEmailKeepsAccountBucket(t *testing.T) {
	rl := newTestRateLimiter()
	defer rl.Stop()
	handler := rateLimitedHandler(rl)

	email := strings.Repeat("a", 254-len("@example.com")) + "@example.com"
	postLogin(handler, "9.9.9.9", `{"email":"`+email+`"}`)
	if n := accountEntries(rl); n != 1 {
		t.Errorf("account buckets = %d, want 1 for a 254-byte email", n)
	}
}
