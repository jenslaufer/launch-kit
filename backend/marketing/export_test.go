package marketing

import "net/http"

// SetHTTPClient sets a custom HTTP client (for testability).
//
// This method lives in a _test.go file on purpose: it is the only way to inject
// an HTTP client into a FlowExecutor, and keeping it test-only means production
// code physically cannot substitute a non-SSRF-safe client. executeWebhookStep
// falls back to urlguard.NewSafeHTTPClient whenever fe.httpClient is nil, so the
// SSRF-safe client is the only reachable prod path — enforced at compile time.
func (fe *FlowExecutor) SetHTTPClient(client *http.Client) {
	fe.httpClient = client
}
