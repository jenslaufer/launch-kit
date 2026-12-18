package marketing

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// (a) unit-test the format guard directly (in-package test may call the
// unexported helper).
func TestValidRecipientID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want bool
	}{
		{"real uuid", uuid.NewString(), true},
		{"fake recipient id", "totally-fake-recipient-id", false},
		{"empty", "", false},
		{"5000-char garbage", strings.Repeat("a", 5000), false},
		{"path traversal", "../../etc/passwd", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validRecipientID(tt.id); got != tt.want {
				t.Errorf("validRecipientID(%q) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
}

// (b) guard: a non-UUID recipient still returns the 200 tracking GIF — no
// error response, no enumeration oracle (mirrors TestTrackOpenReturnsGIF).
func TestTrackOpen_NonUUIDStillReturnsGIF(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/track/not-a-uuid", "", "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Errorf("content-type = %q, want image/gif", ct)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) == 0 {
		t.Error("empty body")
	}
}

// (c) guard: a valid-format UUID with no matching recipient still returns the
// 200 tracking GIF — validation must not turn a DB miss into an error.
func TestTrackOpen_ValidUUIDUnknownRecipientReturnsGIF(t *testing.T) {
	env := newHandlerEnv(t)

	resp := doReq(t, env, "GET", "/track/"+uuid.NewString(), "", "")
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/gif" {
		t.Errorf("content-type = %q, want image/gif", ct)
	}
}
