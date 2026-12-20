package main

import (
	_ "embed"
	"net/http"
	"strings"
)

//go:embed llms.txt
var llmsTemplate string

// llmsHandler serves the agent entry point (llmstxt.org). Links use the
// configured issuer, never the request Host, so the body is the same for every
// caller and needs no cache control.
func llmsHandler(issuer string) http.HandlerFunc {
	body := []byte(strings.ReplaceAll(llmsTemplate, "@ISSUER@", strings.TrimRight(strings.TrimSpace(issuer), "/")))
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(body)
	}
}
