package marketing

import (
	"fmt"
	"sync"
	"time"
)

// LeadCaptureCap limits valid public lead-capture submissions per tenant in
// a fixed window. The per-IP rate limit alone lets rotating IPs mail arbitrary
// addresses through a tenant's SMTP (#431). Counts live in memory and reset on
// restart. A nil cap allows everything.
type LeadCaptureCap struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	windows map[string]leadCaptureWindow
}

type leadCaptureWindow struct {
	start   time.Time
	count   int
	refused bool
}

func NewLeadCaptureCap(limit int, window time.Duration) *LeadCaptureCap {
	return &LeadCaptureCap{limit: limit, window: window, now: time.Now, windows: map[string]leadCaptureWindow{}}
}

// Check counts one submission for tenantID and reports whether it is within
// the cap. firstRefusal is true for the first refused submission in a window,
// so the caller can log a trip once instead of on every request.
func (c *LeadCaptureCap) Check(tenantID string) (ok, firstRefusal bool) {
	if c == nil {
		return true, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	w := c.windows[tenantID]
	if now.Sub(w.start) >= c.window {
		w = leadCaptureWindow{start: now}
	}
	if w.count >= c.limit {
		first := !w.refused
		w.refused = true
		c.windows[tenantID] = w
		return false, first
	}
	w.count++
	c.windows[tenantID] = w
	return true, false
}

// String names the limit, e.g. "limit 100 per 1h0m0s".
func (c *LeadCaptureCap) String() string {
	return fmt.Sprintf("limit %d per %s", c.limit, c.window)
}
