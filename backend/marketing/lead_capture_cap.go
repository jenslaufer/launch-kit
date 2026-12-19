package marketing

import (
	"fmt"
	"sync"
	"time"
)

// leadCaptureIPShare divides a tenant's cap into per-IP shares: one IP may
// spend at most max(1, limit/leadCaptureIPShare) submissions per window, so a
// single source cannot exhaust the cap for everyone.
const leadCaptureIPShare = 10

// LeadCaptureCap limits valid public lead-capture submissions per tenant in
// a fixed window, and per IP within each tenant's window. The per-IP rate limit
// alone lets rotating IPs mail arbitrary addresses through a tenant's SMTP
// (#431). Counts live in memory and reset on restart. A nil cap allows
// everything.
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
	perIP   map[string]int // only IPs that spent, so at most limit entries
}

func NewLeadCaptureCap(limit int, window time.Duration) *LeadCaptureCap {
	return &LeadCaptureCap{limit: limit, window: window, now: time.Now, windows: map[string]leadCaptureWindow{}}
}

// Check reports whether a submission from ip is within tenantID's cap and
// within the IP's share of it. spend counts the submission; without spend
// the check changes no count. firstRefusal is true for the first refusal by
// the tenant cap in a window, so the caller can log a trip once instead of on
// every request.
func (c *LeadCaptureCap) Check(tenantID, ip string, spend bool) (ok, firstRefusal bool) {
	if c == nil {
		return true, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	w := c.windows[tenantID]
	if now.Sub(w.start) >= c.window {
		w = leadCaptureWindow{start: now, perIP: map[string]int{}}
	}
	defer func() { c.windows[tenantID] = w }()
	if w.count >= c.limit {
		first := !w.refused
		w.refused = true
		return false, first
	}
	if w.perIP[ip] >= max(1, c.limit/leadCaptureIPShare) {
		return false, false
	}
	if spend {
		w.count++
		w.perIP[ip]++
	}
	return true, false
}

// String names the limit, e.g. "limit 100 per 1h0m0s".
func (c *LeadCaptureCap) String() string {
	return fmt.Sprintf("limit %d per %s", c.limit, c.window)
}
