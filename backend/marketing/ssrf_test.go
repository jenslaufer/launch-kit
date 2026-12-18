package marketing

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestSender() *CampaignSender {
	return &CampaignSender{
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func TestFetchAttachmentRejectsLoopback(t *testing.T) {
	cs := newTestSender()
	for _, addr := range []string{
		"http://127.0.0.1/file.pdf",
		"http://127.0.0.42/file.pdf",
		"http://[::1]/file.pdf",
	} {
		_, err := cs.fetchAttachment(addr)
		if err == nil {
			t.Errorf("expected error for loopback address %s", addr)
		} else if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "private") &&
			!strings.Contains(err.Error(), "SSRF") && !strings.Contains(err.Error(), "internal") {
			t.Errorf("expected SSRF-related error for %s, got: %v", addr, err)
		}
	}
}

func TestFetchAttachmentRejectsPrivateRanges(t *testing.T) {
	cs := newTestSender()
	for _, addr := range []string{
		"http://10.0.0.1/file.pdf",
		"http://10.255.255.255/file.pdf",
		"http://172.16.0.1/file.pdf",
		"http://172.31.255.255/file.pdf",
		"http://192.168.0.1/file.pdf",
		"http://192.168.1.100/file.pdf",
	} {
		_, err := cs.fetchAttachment(addr)
		if err == nil {
			t.Errorf("expected error for private address %s", addr)
		} else if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "private") &&
			!strings.Contains(err.Error(), "SSRF") && !strings.Contains(err.Error(), "internal") {
			t.Errorf("expected SSRF-related error for %s, got: %v", addr, err)
		}
	}
}

func TestFetchAttachmentRejectsCloudMetadata(t *testing.T) {
	cs := newTestSender()
	_, err := cs.fetchAttachment("http://169.254.169.254/latest/meta-data/")
	if err == nil {
		t.Error("expected error for cloud metadata address")
	} else if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "private") &&
		!strings.Contains(err.Error(), "SSRF") && !strings.Contains(err.Error(), "internal") {
		t.Errorf("expected SSRF-related error, got: %v", err)
	}
}

func TestFetchAttachmentRejectsIPv6Private(t *testing.T) {
	cs := newTestSender()
	for _, addr := range []string{
		"http://[fc00::1]/file.pdf",
		"http://[fd12:3456::1]/file.pdf",
	} {
		_, err := cs.fetchAttachment(addr)
		if err == nil {
			t.Errorf("expected error for IPv6 private address %s", addr)
		} else if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "private") &&
			!strings.Contains(err.Error(), "SSRF") && !strings.Contains(err.Error(), "internal") {
			t.Errorf("expected SSRF-related error for %s, got: %v", addr, err)
		}
	}
}

func TestFetchAttachmentAllowsExternalURL(t *testing.T) {
	// Start a local test server and allow its host through SSRF protection
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Write([]byte("%PDF-test"))
	}))
	defer ts.Close()

	cs := newTestSender()
	// Allow the test server host (simulating an external host)
	host, _, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	cs.AllowHost(host)

	att, err := cs.fetchAttachment(ts.URL + "/doc.pdf")
	if err != nil {
		t.Fatalf("expected allowed host to succeed, got: %v", err)
	}
	if att.Filename != "doc.pdf" {
		t.Errorf("expected filename doc.pdf, got %q", att.Filename)
	}
	if string(att.Data) != "%PDF-test" {
		t.Errorf("unexpected data: %s", att.Data)
	}

	// Scheme validation still works
	_, err = cs.fetchAttachment("ftp://example.com/file.pdf")
	if err == nil {
		t.Error("expected error for ftp scheme")
	}
}

func TestIsPrivateIP(t *testing.T) {
	// Verify isPrivateIP correctly identifies private/internal IPs
	private := []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "::1", "fc00::1", "0.0.0.0"}
	for _, addr := range private {
		ip := net.ParseIP(addr)
		if ip == nil {
			t.Fatalf("failed to parse %s", addr)
		}
		if !isPrivateIP(ip) {
			t.Errorf("expected %s to be private", addr)
		}
	}

	public := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34"}
	for _, addr := range public {
		ip := net.ParseIP(addr)
		if ip == nil {
			t.Fatalf("failed to parse %s", addr)
		}
		if isPrivateIP(ip) {
			t.Errorf("expected %s to be public", addr)
		}
	}
}

func TestFetchAttachmentRejectsDNSRebinding(t *testing.T) {
	// Start a listener on loopback to simulate a DNS rebinding target
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("%PDF-test"))
	})}
	go srv.Serve(listener)
	defer srv.Close()

	cs := newTestSender()

	// Even if we use localhost (which resolves to 127.0.0.1), it should be blocked
	url := fmt.Sprintf("http://localhost:%d/file.pdf", port)
	_, err = cs.fetchAttachment(url)
	if err == nil {
		t.Error("expected error for localhost (DNS rebinding protection)")
	} else if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "private") &&
		!strings.Contains(err.Error(), "SSRF") && !strings.Contains(err.Error(), "internal") {
		t.Errorf("expected SSRF-related error for localhost, got: %v", err)
	}
}
