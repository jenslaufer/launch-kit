package iam

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The password rules (#36). Everything that sets a password a person chose
// goes through here; stored passwords keep working until they are changed.
const (
	minPassword      = 8
	MinAdminPassword = 12
	maxPassword      = 72 // bytes, the bcrypt limit

	breachRangeURL = "https://api.pwnedpasswords.com/range/"
	breachTimeout  = 3 * time.Second
	maxBreachBody  = 256 << 10 // a padded answer is about 40 KB
)

// PasswordError says why a password was refused. Error is the JSON message;
// heading and body are text keys of the hosted pages.
type PasswordError struct {
	msg, heading, body string
	min                int // fills the number into body when set
}

func (e *PasswordError) Error() string { return e.msg }

func (e *PasswordError) bodyText(t texts) string {
	if e.min > 0 {
		return fmt.Sprintf(t.get(e.body), e.min)
	}
	return t.get(e.body)
}

// ErrPasswordBreached refuses a password that a known data breach lists.
var ErrPasswordBreached = &PasswordError{
	msg:     "password appears in a known data breach, choose another one",
	heading: "pw.breached", body: "pw.breached_body",
}

// minPasswordFor returns the minimum length for a user with role.
func minPasswordFor(role string) int {
	if role == "admin" {
		return MinAdminPassword
	}
	return minPassword
}

// CheckPasswordLength checks the length rules for a user with role. A refusal
// is a *PasswordError.
func CheckPasswordLength(password, role string) error {
	if least := minPasswordFor(role); len(password) < least {
		return &PasswordError{
			msg:     fmt.Sprintf("password must be at least %d characters", least),
			heading: "pw.short", body: "pw.short_body", min: least,
		}
	}
	if len(password) > maxPassword {
		return &PasswordError{msg: "password must not exceed 72 bytes", heading: "pw.long", body: "pw.long_body"}
	}
	return nil
}

// CheckPassword checks the length rules and, when switched on, the breach
// list. A refusal is a *PasswordError.
func (s *Store) CheckPassword(password, role string) error {
	if err := CheckPasswordLength(password, role); err != nil {
		return err
	}
	return s.checkBreach(password)
}

// checkBreach refuses a breached password. It fails open: an outage of the
// range API must not block sign-ups or resets.
func (s *Store) checkBreach(password string) error {
	hit, err := s.PasswordBreached(password)
	if err != nil {
		log.Printf("[iam.password] breach check skipped, password accepted: %v", err)
	}
	if hit {
		return ErrPasswordBreached
	}
	return nil
}

// EnableBreachCheck turns on PASSWORD_BREACH_CHECK for this store and every
// store ForTenant derives from it afterwards.
func (s *Store) EnableBreachCheck() {
	s.breach = &http.Client{
		Timeout:       breachTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// PasswordBreached asks the Have I Been Pwned range API whether password is
// in a known breach; switched off it answers false without a request. Only the
// first 5 hex characters of the SHA-1 leave the server (k-anonymity), the
// match happens here. The error is safe to log. The request does not follow
// the caller's context: a client that hangs up must not skip the check.
func (s *Store) PasswordBreached(password string) (bool, error) {
	if s.breach == nil {
		return false, nil
	}
	sum := sha1.Sum([]byte(password))
	hash := hex.EncodeToString(sum[:])
	req, err := http.NewRequest(http.MethodGet, breachRangeURL+strings.ToUpper(hash[:5]), nil)
	if err != nil {
		return false, errors.New("build range request")
	}
	req.Header.Set("Add-Padding", "true") // hides the result size on the wire
	req.Header.Set("User-Agent", "launch-kit")
	resp, err := s.breach.Do(req)
	if err != nil {
		// *url.Error prints the URL, which ends in the hash prefix.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("range API answered %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBreachBody+1))
	if err != nil {
		return false, errors.New("range API answer broke off")
	}
	if len(body) > maxBreachBody {
		return false, errors.New("range API answer too large")
	}
	lines := bufio.NewScanner(bytes.NewReader(body))
	for lines.Scan() {
		suffix, count, ok := strings.Cut(strings.TrimSpace(lines.Text()), ":")
		if !ok {
			return false, errors.New("range API answer has an unknown format")
		}
		if strings.EqualFold(suffix, hash[5:]) {
			return count != "0", nil // padding lines count 0
		}
	}
	return false, lines.Err()
}

// writePasswordError answers a refused password as JSON, or as the page that
// links back to the form at retryURL.
func writePasswordError(w http.ResponseWriter, r *http.Request, err error, isJSON bool, retryURL string) {
	var pe *PasswordError
	if !errors.As(err, &pe) {
		log.Printf("[iam.password] check failed: %v", err)
		WriteError(w, http.StatusInternalServerError, "server_error", "password check failed")
		return
	}
	if isJSON {
		WriteError(w, http.StatusBadRequest, "invalid_request", pe.Error())
		return
	}
	passwordError(w, r, pe.heading, pe.bodyText(authCtxFor(r).t), retryURL)
}
