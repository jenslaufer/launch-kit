package suppression

import (
	"crypto"
	"crypto/rsa"
	_ "crypto/sha1" // SignatureVersion 1
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// snsMessage is the JSON body Amazon SNS posts to an HTTPS subscription.
type snsMessage struct {
	Type             string
	MessageId        string
	Token            string
	TopicArn         string
	Subject          *string // signed only when present
	Message          string
	Timestamp        string
	SignatureVersion string
	Signature        string
	SigningCertURL   string
	SubscribeURL     string
}

const (
	typeNotification = "Notification"
	typeSubscribe    = "SubscriptionConfirmation"
	typeUnsubscribe  = "UnsubscribeConfirmation"
)

var errUnknownType = errors.New("unknown SNS message type")

// stringToSign builds the canonical string of the AWS docs: each signed
// field as "Key\nValue\n", in a fixed order per message type.
func (m *snsMessage) stringToSign() (string, error) {
	type kv struct{ k, v string }
	var fields []kv
	switch m.Type {
	case typeNotification:
		fields = []kv{{"Message", m.Message}, {"MessageId", m.MessageId}}
		if m.Subject != nil {
			fields = append(fields, kv{"Subject", *m.Subject})
		}
		fields = append(fields, kv{"Timestamp", m.Timestamp}, kv{"TopicArn", m.TopicArn}, kv{"Type", m.Type})
	case typeSubscribe, typeUnsubscribe:
		fields = []kv{{"Message", m.Message}, {"MessageId", m.MessageId}, {"SubscribeURL", m.SubscribeURL},
			{"Timestamp", m.Timestamp}, {"Token", m.Token}, {"TopicArn", m.TopicArn}, {"Type", m.Type}}
	default:
		return "", errUnknownType
	}
	var b strings.Builder
	for _, f := range fields {
		b.WriteString(f.k + "\n" + f.v + "\n")
	}
	return b.String(), nil
}

var snsHost = regexp.MustCompile(`^sns\.[a-z0-9-]+\.amazonaws\.com$`)

// SNSURL reports whether u is https on sns.<region>.amazonaws.com, without
// user info or port. Only such URLs are fetched.
func SNSURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && snsHost.MatchString(u.Host)
}

const (
	maxCertBytes  = 16 << 10
	maxCachedKeys = 64
	fetchTimeout  = 10 * time.Second
)

// Verifier checks SNS signatures and confirms subscriptions. The zero value
// is ready for production.
type Verifier struct {
	// Client fetches certificates and SubscribeURLs; nil: a client with a
	// timeout that follows no redirects.
	Client *http.Client
	// AllowURL decides which URLs may be fetched; nil: SNSURL.
	AllowURL func(*url.URL) bool

	mu   sync.Mutex
	keys map[string]*rsa.PublicKey
}

var defaultClient = &http.Client{
	Timeout:       fetchTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (v *Verifier) client() *http.Client {
	if v.Client != nil {
		return v.Client
	}
	return defaultClient
}

func (v *Verifier) allowed(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return nil, false
	}
	if v.AllowURL != nil {
		return u, v.AllowURL(u)
	}
	return u, SNSURL(u)
}

// Verify checks the signature of m with the certificate at SigningCertURL.
func (v *Verifier) Verify(m *snsMessage) error {
	var hash crypto.Hash
	switch m.SignatureVersion {
	case "1":
		hash = crypto.SHA1
	case "2":
		hash = crypto.SHA256
	default:
		return fmt.Errorf("unsupported SignatureVersion %q", m.SignatureVersion)
	}
	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil || len(sig) == 0 {
		return errors.New("missing or malformed signature")
	}
	data, err := m.stringToSign()
	if err != nil {
		return err
	}
	key, err := v.key(m.SigningCertURL)
	if err != nil {
		return err
	}
	h := hash.New()
	h.Write([]byte(data))
	return rsa.VerifyPKCS1v15(key, hash, h.Sum(nil), sig)
}

// key returns the RSA key of the certificate at raw, cached by URL.
func (v *Verifier) key(raw string) (*rsa.PublicKey, error) {
	if _, ok := v.allowed(raw); !ok {
		return nil, errors.New("SigningCertURL not on an SNS host")
	}
	v.mu.Lock()
	k := v.keys[raw]
	v.mu.Unlock()
	if k != nil {
		return k, nil
	}
	body, err := v.get(raw, maxCertBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch signing cert: %w", err)
	}
	block, _ := pem.Decode(body)
	if block == nil {
		return nil, errors.New("signing cert: no PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("signing cert: %w", err)
	}
	k, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("signing cert: not an RSA key")
	}
	v.mu.Lock()
	if v.keys == nil || len(v.keys) >= maxCachedKeys {
		v.keys = map[string]*rsa.PublicKey{}
	}
	v.keys[raw] = k
	v.mu.Unlock()
	return k, nil
}

// get fetches raw and reads at most limit bytes; a redirect or a non-200
// answer is an error.
func (v *Verifier) get(raw string, limit int64) ([]byte, error) {
	resp, err := v.client().Get(raw)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errors.New("response too large")
	}
	return body, nil
}

var errSubscribeURL = errors.New("SubscribeURL not on an SNS host")

// confirm visits the SubscribeURL of a verified SubscriptionConfirmation.
func (v *Verifier) confirm(raw string) error {
	if _, ok := v.allowed(raw); !ok {
		return errSubscribeURL
	}
	_, err := v.get(raw, 64<<10)
	return err
}
