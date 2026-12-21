package suppression

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	_ "modernc.org/sqlite"
)

const testTopic = "arn:aws:sns:eu-central-1:123456789012:ses-feedback"

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(newTestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// snsFake plays Amazon SNS: a TLS server that serves the signing certificate
// and counts subscription confirmations, plus the key that signs messages.
type snsFake struct {
	srv       *httptest.Server
	key       *rsa.PrivateKey
	certURL   string
	certHits  atomic.Int32
	confirmed atomic.Int32
}

func newSNSFake(t *testing.T) *snsFake {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	f := &snsFake{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/SimpleNotificationService-test.pem", func(w http.ResponseWriter, r *http.Request) {
		f.certHits.Add(1)
		w.Write(certPEM)
	})
	mux.HandleFunc("/confirm", func(w http.ResponseWriter, r *http.Request) {
		f.confirmed.Add(1)
		w.Write([]byte("<ConfirmSubscriptionResponse/>"))
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	f.certURL = f.srv.URL + "/SimpleNotificationService-test.pem"
	return f
}

// verifier trusts only the fake's host, so tests never reach AWS.
func (f *snsFake) verifier() *Verifier {
	host := strings.TrimPrefix(f.srv.URL, "https://")
	return &Verifier{
		Client:   f.srv.Client(),
		AllowURL: func(u *url.URL) bool { return u.Scheme == "https" && u.Host == host },
	}
}

// stringToSign builds the canonical string by hand from the AWS docs, apart
// from the code under test.
func stringToSign(m map[string]string) string {
	keys := []string{"Message", "MessageId", "Subject", "Timestamp", "TopicArn", "Type"}
	if m["Type"] != "Notification" {
		keys = []string{"Message", "MessageId", "SubscribeURL", "Timestamp", "Token", "TopicArn", "Type"}
	}
	var b strings.Builder
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		b.WriteString(k + "\n" + v + "\n")
	}
	return b.String()
}

// sign sets SignatureVersion, SigningCertURL and Signature on m.
func (f *snsFake) sign(t *testing.T, m map[string]string, version string) {
	t.Helper()
	m["SignatureVersion"] = version
	if _, ok := m["SigningCertURL"]; !ok {
		m["SigningCertURL"] = f.certURL
	}
	data := []byte(stringToSign(m))
	var sig []byte
	var err error
	if version == "1" {
		sum := sha1.Sum(data)
		sig, err = rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA1, sum[:])
	} else {
		sum := sha256.Sum256(data)
		sig, err = rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	}
	if err != nil {
		t.Fatal(err)
	}
	m["Signature"] = base64.StdEncoding.EncodeToString(sig)
}

// notification wraps an SES event in an SNS Notification envelope.
func notification(sesJSON string) map[string]string {
	return map[string]string{
		"Type":      "Notification",
		"MessageId": "sns-msg-1",
		"TopicArn":  testTopic,
		"Message":   sesJSON,
		"Timestamp": "2026-12-21T10:00:00.000Z",
	}
}

func bounceJSON(bounceType, sesMessageID string, addrs ...string) string {
	recips := make([]map[string]string, len(addrs))
	for i, a := range addrs {
		recips[i] = map[string]string{"emailAddress": a}
	}
	b, _ := json.Marshal(map[string]any{
		"notificationType": "Bounce",
		"bounce": map[string]any{
			"bounceType": bounceType, "bounceSubType": "General", "bouncedRecipients": recips,
		},
		"mail": map[string]any{"messageId": sesMessageID, "destination": addrs},
	})
	return string(b)
}

func complaintJSON(sesMessageID string, addrs ...string) string {
	recips := make([]map[string]string, len(addrs))
	for i, a := range addrs {
		recips[i] = map[string]string{"emailAddress": a}
	}
	b, _ := json.Marshal(map[string]any{
		"notificationType": "Complaint",
		"complaint": map[string]any{
			"complaintFeedbackType": "abuse", "complainedRecipients": recips,
		},
		"mail": map[string]any{"messageId": sesMessageID},
	})
	return string(b)
}

// feedbackEnv is a FeedbackHandler on a fresh store, trusting the fake SNS.
type feedbackEnv struct {
	store *Store
	sns   *snsFake
	h     *FeedbackHandler
}

func newFeedbackEnv(t *testing.T) *feedbackEnv {
	t.Helper()
	f := newSNSFake(t)
	s := newTestStore(t)
	return &feedbackEnv{store: s, sns: f, h: &FeedbackHandler{Store: s, Verifier: f.verifier(), TopicARNs: []string{testTopic}}}
}

func (e *feedbackEnv) post(t *testing.T, m map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(m)
	return e.postRaw(string(body))
}

func (e *feedbackEnv) postRaw(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/ses-feedback", strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain; charset=UTF-8")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *feedbackEnv) count(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.store.db.QueryRow("SELECT COUNT(*) FROM email_suppressions").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// failTransport fails the test on any outgoing request.
type failTransport struct {
	t    *testing.T
	mu   sync.Mutex
	urls []string
}

func (f *failTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.urls = append(f.urls, r.URL.String())
	f.mu.Unlock()
	f.t.Errorf("unexpected request to %s", r.URL)
	return nil, http.ErrHandlerTimeout
}

func newAuditLog(t *testing.T, db *sql.DB) *audit.Log {
	t.Helper()
	l, err := audit.NewLog(db)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

const okBody = "{\"status\":\"ok\"}\n"

func httptestDo(h http.Handler, method, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, "/ses-feedback", strings.NewReader(body)))
	return rec
}
