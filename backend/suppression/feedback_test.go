package suppression

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// --- Signature verification ---

func TestFeedback_ValidV1PermanentBounceSuppresses(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0001", "x@example.com"))
	e.sns.sign(t, m, "1")

	rec := e.post(t, m)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body)
	}
	got, err := e.store.Get("x@example.com")
	if err != nil || got == nil {
		t.Fatalf("x@example.com not suppressed: %v", err)
	}
	if got.Reason != ReasonBounce || got.MessageID != "ses-0001" || got.Source != SourceSES || got.ID == "" || got.CreatedAt.IsZero() {
		t.Errorf("entry = %+v, want reason bounce, SES message id ses-0001, id and time", got)
	}
}

func TestFeedback_ValidV2Accepted(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0002", "v2@example.com"))
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body)
	}
	if got, _ := e.store.Get("v2@example.com"); got == nil {
		t.Error("v2@example.com not suppressed")
	}
}

// Subject takes part in the string to sign when the message has one.
func TestFeedback_SignatureCoversSubject(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0003", "subj@example.com"))
	m["Subject"] = "Amazon SES Email Event Notification"
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("signed with subject: status = %d %s, want 200", rec.Code, rec.Body)
	}

	m["Subject"] = "changed"
	if rec := e.post(t, m); rec.Code != http.StatusForbidden {
		t.Errorf("changed subject: status = %d, want 403", rec.Code)
	}
}

func TestFeedback_InvalidSignatureRejected(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0004", "x@example.com"))
	e.sns.sign(t, m, "1")
	m["Message"] = bounceJSON("Permanent", "ses-0004", "victim@example.com")

	rec := e.post(t, m)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	if n := e.count(t); n != 0 {
		t.Errorf("%d suppressions after a forged message, want 0", n)
	}
}

func TestFeedback_MissingOrBrokenSignatureRejected(t *testing.T) {
	cases := map[string]func(m map[string]string){
		"no signature":         func(m map[string]string) { delete(m, "Signature") },
		"empty signature":      func(m map[string]string) { m["Signature"] = "" },
		"not base64":           func(m map[string]string) { m["Signature"] = "!!!" },
		"no version":           func(m map[string]string) { delete(m, "SignatureVersion") },
		"unknown version":      func(m map[string]string) { m["SignatureVersion"] = "3" },
		"v1 signature as v2":   func(m map[string]string) { m["SignatureVersion"] = "2" },
		"no signing cert URL":  func(m map[string]string) { delete(m, "SigningCertURL") },
		"cert URL not parsing": func(m map[string]string) { m["SigningCertURL"] = "https://%zz" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			e := newFeedbackEnv(t)
			m := notification(bounceJSON("Permanent", "ses-0005", "x@example.com"))
			e.sns.sign(t, m, "1")
			mutate(m)
			if rec := e.post(t, m); rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", rec.Code)
			}
			if n := e.count(t); n != 0 {
				t.Errorf("%d suppressions, want 0", n)
			}
		})
	}
}

// With the production URL check, a cert URL off sns.<region>.amazonaws.com is
// never fetched and the message is rejected.
func TestFeedback_BadSigningCertURLNeverFetched(t *testing.T) {
	for _, certURL := range []string{
		"http://sns.eu-central-1.amazonaws.com/SimpleNotificationService-x.pem",
		"https://evil.example.com/SimpleNotificationService-x.pem",
		"https://sns.eu-central-1.amazonaws.com.evil.com/SimpleNotificationService-x.pem",
		"https://sns.eu-central-1.amazonaws.com@evil.com/SimpleNotificationService-x.pem",
		"https://user:pw@sns.eu-central-1.amazonaws.com/SimpleNotificationService-x.pem",
		"https://sns.eu-central-1.amazonaws.com:8443/SimpleNotificationService-x.pem",
		"https://evilsns.eu-central-1.amazonaws.com/SimpleNotificationService-x.pem",
		"https://sns.eu.central.1.amazonaws.com/SimpleNotificationService-x.pem",
		"https://s3.eu-central-1.amazonaws.com/SimpleNotificationService-x.pem",
	} {
		t.Run(certURL, func(t *testing.T) {
			e := newFeedbackEnv(t)
			ft := &failTransport{t: t}
			e.h.Verifier = &Verifier{Client: &http.Client{Transport: ft}}
			m := notification(bounceJSON("Permanent", "ses-0006", "x@example.com"))
			m["SigningCertURL"] = certURL
			e.sns.sign(t, m, "2")
			if rec := e.post(t, m); rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", rec.Code)
			}
			if n := e.count(t); n != 0 {
				t.Errorf("%d suppressions, want 0", n)
			}
		})
	}
}

func TestSNSURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://sns.eu-central-1.amazonaws.com/SimpleNotificationService-abc.pem": true,
		"https://sns.us-gov-west-1.amazonaws.com/x.pem":                            true,
		"https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription&Token=t":  true,
		"http://sns.eu-central-1.amazonaws.com/x.pem":                              false,
		"https://sns.eu-central-1.amazonaws.com.evil.com/x.pem":                    false,
		"https://sns.eu-central-1.amazonaws.com@evil.com/x.pem":                    false,
		"https://a@sns.eu-central-1.amazonaws.com/x.pem":                           false,
		"https://sns.eu-central-1.amazonaws.com:443/x.pem":                         false,
		"https://sns.eu-central-1.amazonaws.com./x.pem":                            false,
		"https://SNS.EU-CENTRAL-1.AMAZONAWS.COM/x.pem":                             false,
		"https://sns.amazonaws.com/x.pem":                                          false,
		"https://xsns.eu-central-1.amazonaws.com/x.pem":                            false,
		"https://sns.eu-central-1.amazonaws.com.cn.evil/x.pem":                     false,
		"https://evil.com/sns.eu-central-1.amazonaws.com":                          false,
		"//sns.eu-central-1.amazonaws.com/x.pem":                                   false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if got := SNSURL(u); got != want {
			t.Errorf("SNSURL(%s) = %v, want %v", raw, got, want)
		}
	}
}

// The certificate is fetched once per URL and then served from the cache.
func TestFeedback_CertCachedByURL(t *testing.T) {
	e := newFeedbackEnv(t)
	for i, addr := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		m := notification(bounceJSON("Permanent", "ses-c"+string(rune('0'+i)), addr))
		e.sns.sign(t, m, "2")
		if rec := e.post(t, m); rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	}
	if n := e.sns.certHits.Load(); n != 1 {
		t.Errorf("cert fetched %d times, want 1", n)
	}
}

func TestFeedback_CertFetchRefusesRedirectsAndHugeBodies(t *testing.T) {
	v := &Verifier{}
	if v.client().CheckRedirect == nil || v.client().Timeout == 0 {
		t.Error("default client must refuse redirects and carry a timeout")
	}
	if maxCertBytes > 64<<10 {
		t.Errorf("maxCertBytes = %d, want at most 64 KiB", maxCertBytes)
	}
}

// --- Message types and topics ---

func TestFeedback_UnknownTypeRejected(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0007", "x@example.com"))
	m["Type"] = "SomethingElse"
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if n := e.sns.certHits.Load(); n != 0 {
		t.Errorf("cert fetched for an unknown type")
	}
}

func TestFeedback_MalformedBodyRejected(t *testing.T) {
	e := newFeedbackEnv(t)
	for _, body := range []string{"", "not json", "[]", `{"Type":1}`} {
		if rec := e.postRaw(body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
	}
}

func TestFeedback_BodyLimit(t *testing.T) {
	e := newFeedbackEnv(t)
	rec := e.postRaw(`{"Type":"Notification","Message":"` + strings.Repeat("a", maxBodyBytes) + `"}`)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestFeedback_OnlyPOST(t *testing.T) {
	e := newFeedbackEnv(t)
	rec := httptestDo(e.h, http.MethodGet, "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
}

func TestFeedback_TopicAllowList(t *testing.T) {
	e := newFeedbackEnv(t)
	e.h.TopicARNs = ParseTopicARNs(" arn:aws:sns:eu-west-1:1:other , " + testTopic + " ")

	m := notification(bounceJSON("Permanent", "ses-0008", "x@example.com"))
	m["TopicArn"] = "arn:aws:sns:eu-central-1:999999999999:foreign"
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusForbidden {
		t.Errorf("foreign topic: status = %d, want 403", rec.Code)
	}
	if n := e.count(t); n != 0 {
		t.Errorf("%d suppressions from a foreign topic, want 0", n)
	}
	if n := e.sns.certHits.Load(); n != 0 {
		t.Error("cert fetched for a foreign topic")
	}

	m = notification(bounceJSON("Permanent", "ses-0009", "x@example.com"))
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Errorf("listed topic: status = %d, want 200", rec.Code)
	}
}

// Without SES_SNS_TOPIC_ARN the endpoint is off: any AWS account could
// otherwise subscribe it to its own topic and suppress any address.
func TestFeedback_OffWithoutTopicList(t *testing.T) {
	e := newFeedbackEnv(t)
	e.h.TopicARNs = nil

	for _, m := range []map[string]string{
		notification(bounceJSON("Permanent", "ses-0010", "x@example.com")),
		confirmation(e.sns),
	} {
		e.sns.sign(t, m, "2")
		if rec := e.post(t, m); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", m["Type"], rec.Code)
		}
	}
	if n := e.count(t); n != 0 {
		t.Errorf("%d suppressions without a topic list, want 0", n)
	}
	if n := e.sns.certHits.Load(); n != 0 {
		t.Errorf("%d fetches without a topic list, want 0", n)
	}
}

func TestParseTopicARNs(t *testing.T) {
	if got := ParseTopicARNs(""); got != nil {
		t.Errorf("empty = %v, want nil", got)
	}
	got := ParseTopicARNs("a, ,b,")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("got %v, want [a b]", got)
	}
}

// --- Subscription confirmation ---

func confirmation(f *snsFake) map[string]string {
	return map[string]string{
		"Type":         "SubscriptionConfirmation",
		"MessageId":    "sns-sub-1",
		"Token":        "tok",
		"TopicArn":     testTopic,
		"Message":      "You have chosen to subscribe to the topic.",
		"SubscribeURL": f.srv.URL + "/confirm?Action=ConfirmSubscription&Token=tok",
		"Timestamp":    "2026-12-21T10:00:00.000Z",
	}
}

func TestFeedback_SubscriptionConfirmedWhenSigned(t *testing.T) {
	e := newFeedbackEnv(t)
	m := confirmation(e.sns)
	e.sns.sign(t, m, "1")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s, want 200", rec.Code, rec.Body)
	}
	if n := e.sns.confirmed.Load(); n != 1 {
		t.Errorf("SubscribeURL visited %d times, want 1", n)
	}
}

func TestFeedback_SubscriptionNotConfirmedWhenUnsigned(t *testing.T) {
	e := newFeedbackEnv(t)
	m := confirmation(e.sns)
	e.sns.sign(t, m, "2")
	m["Token"] = "other"
	if rec := e.post(t, m); rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	delete(m, "Signature")
	if rec := e.post(t, m); rec.Code != http.StatusForbidden {
		t.Errorf("no signature: status = %d, want 403", rec.Code)
	}
	if n := e.sns.confirmed.Load(); n != 0 {
		t.Errorf("SubscribeURL visited %d times, want 0", n)
	}
}

// A signed confirmation whose SubscribeURL fails the URL check is not visited.
func TestFeedback_SubscribeURLChecked(t *testing.T) {
	e := newFeedbackEnv(t)
	m := confirmation(e.sns)
	m["SubscribeURL"] = "https://evil.example.com/confirm"
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	if n := e.sns.confirmed.Load(); n != 0 {
		t.Errorf("SubscribeURL visited %d times, want 0", n)
	}
}

// An unsubscribe confirmation is accepted but never visits its URL: that
// would subscribe the endpoint again.
func TestFeedback_UnsubscribeConfirmationIgnored(t *testing.T) {
	e := newFeedbackEnv(t)
	m := confirmation(e.sns)
	m["Type"] = "UnsubscribeConfirmation"
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if n := e.sns.confirmed.Load(); n != 0 {
		t.Errorf("SubscribeURL visited %d times, want 0", n)
	}
}

// --- SES events ---

func TestFeedback_ComplaintSuppresses(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(complaintJSON("ses-0010", "y@example.com"))
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	got, _ := e.store.Get("y@example.com")
	if got == nil || got.Reason != ReasonComplaint || got.MessageID != "ses-0010" || got.Source != SourceSES {
		t.Errorf("entry = %+v, want complaint with ses-0010", got)
	}
}

func TestFeedback_TransientBounceDoesNotSuppress(t *testing.T) {
	for _, typ := range []string{"Transient", "Undetermined"} {
		e := newFeedbackEnv(t)
		m := notification(bounceJSON(typ, "ses-0011", "soft@example.com"))
		e.sns.sign(t, m, "2")
		if rec := e.post(t, m); rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", typ, rec.Code)
		}
		if n := e.count(t); n != 0 {
			t.Errorf("%s bounce suppressed %d addresses, want 0", typ, n)
		}
	}
}

func TestFeedback_DuplicateNotificationOneRow(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0012", "x@example.com", "X@Example.com"))
	e.sns.sign(t, m, "2")
	for i := 0; i < 3; i++ {
		rec := e.post(t, m)
		if rec.Code != http.StatusOK || rec.Body.String() != okBody {
			t.Fatalf("post %d = %d %q, want 200 %q", i, rec.Code, rec.Body, okBody)
		}
	}
	if n := e.count(t); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
}

func TestFeedback_MultipleRecipientsNormalized(t *testing.T) {
	e := newFeedbackEnv(t)
	m := notification(bounceJSON("Permanent", "ses-0013", " A@Example.COM ", `"Bea" <b@example.com>`))
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	for _, addr := range []string{"a@example.com", "b@example.com"} {
		if got, _ := e.store.Get(addr); got == nil {
			t.Errorf("%s not suppressed", addr)
		}
	}
}

// Event publishing (configuration sets) names the type eventType.
func TestFeedback_EventPublishingFormat(t *testing.T) {
	e := newFeedbackEnv(t)
	msg := strings.Replace(bounceJSON("Permanent", "ses-0014", "ev@example.com"), `"notificationType"`, `"eventType"`, 1)
	m := notification(msg)
	e.sns.sign(t, m, "2")
	if rec := e.post(t, m); rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got, _ := e.store.Get("ev@example.com"); got == nil {
		t.Error("eventType Bounce not handled")
	}
}

// Delivery events and unreadable SES payloads change nothing and still get
// 200, so SNS does not retry them for days.
func TestFeedback_OtherEventsIgnored(t *testing.T) {
	e := newFeedbackEnv(t)
	for _, msg := range []string{`{"notificationType":"Delivery","mail":{"messageId":"m"}}`, "not json"} {
		m := notification(msg)
		e.sns.sign(t, m, "2")
		if rec := e.post(t, m); rec.Code != http.StatusOK {
			t.Errorf("%q: status = %d, want 200", msg, rec.Code)
		}
	}
	if n := e.count(t); n != 0 {
		t.Errorf("%d rows, want 0", n)
	}
}
