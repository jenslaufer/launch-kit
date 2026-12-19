package marketing

import (
	"fmt"
	"net/netip"
	"sync"
	"time"
)

// leadCaptureIPShare divides a tenant's cap into per-IP shares: one IP may
// send at most max(1, limit/leadCaptureIPShare) submissions per window, so a
// single source cannot exhaust the cap for everyone.
const leadCaptureIPShare = 10

// leadCaptureMaxIPs bounds the IPs tracked per tenant window. When full, new
// IPs are refused until the window ends.
const leadCaptureMaxIPs = 10000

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
	perIP   map[string]int // at most leadCaptureMaxIPs entries
}

func NewLeadCaptureCap(limit int, window time.Duration) *LeadCaptureCap {
	return &LeadCaptureCap{limit: limit, window: window, now: time.Now, windows: map[string]leadCaptureWindow{}}
}

// Check reports whether a submission from ip is within tenantID's cap and
// within the IP's share of it. Every allowed submission spends the IP's share,
// so the share cannot tell known from unknown segments; only a known segment
// spends the tenant cap, so bogus segment names cannot use it up.
// firstRefusal is true for the first refusal by the tenant cap in a window, so
// the caller can log a trip once instead of on every request.
func (c *LeadCaptureCap) Check(tenantID, ip string, knownSegment bool) (ok, firstRefusal bool) {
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
	key := ipShareKey(ip)
	n, seen := w.perIP[key]
	if n >= max(1, c.limit/leadCaptureIPShare) || (!seen && len(w.perIP) >= leadCaptureMaxIPs) {
		return false, false
	}
	w.perIP[key] = n + 1
	if knownSegment {
		w.count++
	}
	return true, false
}

// ipShareKey groups IPv6 clients by their /64, which one client usually
// holds whole; IPv4 addresses and unparsable values stay as they are.
func ipShareKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is6() || addr.Is4In6() {
		return ip
	}
	p, _ := addr.Prefix(64)
	return p.String()
}

// String names the limit, e.g. "limit 100 per 1h0m0s".
func (c *LeadCaptureCap) String() string {
	return fmt.Sprintf("limit %d per %s", c.limit, c.window)
}
