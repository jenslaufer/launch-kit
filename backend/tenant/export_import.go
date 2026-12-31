package tenant

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/branding"
	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"golang.org/x/crypto/bcrypt"
)

// --- Config types for import ---

type ImportConfig struct {
	Slug                string           `json:"slug"`
	Name                string           `json:"name"`
	RegistrationEnabled bool             `json:"registration_enabled"`
	SMTP                *SMTPConfig      `json:"smtp,omitempty"`
	Admin               *AdminConfig     `json:"admin,omitempty"`
	Users               []UserConfig     `json:"users,omitempty"`
	Clients             []ClientConfig   `json:"clients,omitempty"`
	Segments            []SegmentConfig  `json:"segments,omitempty"`
	Contacts            []ContactConfig  `json:"contacts,omitempty"`
	Mails               []MailConfig     `json:"mails,omitempty"`
	Campaigns           []CampaignConfig `json:"campaigns,omitempty"`
	Branding            *BrandingConfig  `json:"branding,omitempty"`
}

// BrandingConfig carries a tenant's branding through export and import. The
// logo travels base64-encoded.
type BrandingConfig struct {
	branding.Settings
	LogoBase64 string `json:"logo_base64,omitempty"`
	LogoType   string `json:"logo_type,omitempty"`
}

// decode validates the branding like the API does and returns the settings
// and logo bytes (nil without logo).
func (c *BrandingConfig) decode() (branding.Settings, []byte, error) {
	set, _, errs := c.Settings.Validate()
	if len(errs) > 0 {
		return set, nil, fmt.Errorf("invalid branding: %s: %s", errs[0].Field, errs[0].Message)
	}
	if c.LogoBase64 == "" {
		return set, nil, nil
	}
	logo, err := base64.StdEncoding.DecodeString(c.LogoBase64)
	if err != nil {
		return set, nil, fmt.Errorf("invalid branding: logo_base64: %w", err)
	}
	if err := branding.CheckLogo(logo, c.LogoType); err != nil {
		return set, nil, fmt.Errorf("invalid branding: logo: %w", err)
	}
	return set, logo, nil
}

type MailConfig struct {
	ID            string     `json:"id,omitempty"`
	Slug          string     `json:"slug"`
	Subject       string     `json:"subject"`
	HTMLBody      string     `json:"html_body"`
	FromName      string     `json:"from_name"`
	FromEmail     string     `json:"from_email"`
	AttachmentIDs []string   `json:"attachment_ids,omitempty"`
	CreatedAt     *time.Time `json:"created_at,omitempty"`
}

type AdminConfig struct {
	Email    string `json:"email"`
	Password string `json:"password,omitempty"`
}

type UserConfig struct {
	Email        string `json:"email"`
	Password     string `json:"password,omitempty"`
	PasswordHash string `json:"password_hash,omitempty"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	// EmailVerified is nil in exports from before #430; see emailVerified.
	EmailVerified *bool `json:"email_verified,omitempty"`
	// TwoFactor is the user's active TOTP (#33) as sealed JSON of an
	// iam.TwoFactorExport. Only a migration export carries it.
	TwoFactor string `json:"two_factor,omitempty"`
}

// emailVerified is the imported user's users.email_verified. Exports from
// before #430 lack it: admins count as verified, everyone else not.
func (u UserConfig) emailVerified() bool {
	if u.EmailVerified != nil {
		return *u.EmailVerified
	}
	return u.Role == "admin"
}

type ClientConfig struct {
	ClientID         string   `json:"client_id,omitempty"`
	Secret           string   `json:"secret,omitempty"`
	SecretHash       string   `json:"secret_hash,omitempty"`
	Name             string   `json:"name"`
	RedirectURIs     []string `json:"redirect_uris"`
	Public           bool     `json:"public,omitempty"`
	CanCreateTenants bool     `json:"can_create_tenants,omitempty"`
	CanUseAdminAPI   bool     `json:"can_use_admin_api,omitempty"`

	PostLogoutRedirectURIs []string `json:"post_logout_redirect_uris,omitempty"`
	APIKeyScopes           []string `json:"api_key_scopes,omitempty"`
}

type SegmentConfig struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	ConfirmMailSlug string `json:"confirm_mail_slug,omitempty"`
	ConfirmLocale   string `json:"confirm_locale,omitempty"`
	ConfirmPageURL  string `json:"confirm_page_url,omitempty"`
}

type ContactConfig struct {
	Email         string            `json:"email"`
	Name          string            `json:"name"`
	Segments      []string          `json:"segments,omitempty"`
	ConsentSource string            `json:"consent_source"`
	Unsubscribed  *bool             `json:"unsubscribed,omitempty"`
	ConsentAt     *time.Time        `json:"consent_at,omitempty"`
	CreatedAt     *time.Time        `json:"created_at,omitempty"`
	InviteToken   *string           `json:"invite_token,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
}

type CampaignConfig struct {
	MailSlug   string                    `json:"mail_slug,omitempty"`
	Segments   []string                  `json:"segments,omitempty"`
	Status     string                    `json:"status,omitempty"`
	SentAt     *time.Time                `json:"sent_at,omitempty"`
	CreatedAt  *time.Time                `json:"created_at,omitempty"`
	Recipients []CampaignRecipientConfig `json:"recipients,omitempty"`
	// Legacy fields for backward compatibility with old export format
	Subject       string `json:"subject,omitempty"`
	HTMLBody      string `json:"html_body,omitempty"`
	FromName      string `json:"from_name,omitempty"`
	FromEmail     string `json:"from_email,omitempty"`
	AttachmentURL string `json:"attachment_url,omitempty"`
}

type CampaignRecipientConfig struct {
	ContactEmail string     `json:"contact_email"`
	Status       string     `json:"status"`
	ErrorMessage string     `json:"error_message,omitempty"`
	SentAt       *time.Time `json:"sent_at,omitempty"`
	OpenedAt     *time.Time `json:"opened_at,omitempty"`
}

type ImportResult struct {
	TenantID string
	Skipped  bool
	Clients  []ClientImported
	Warnings []string
}

// ClientImported holds created client details for import responses.
type ClientImported struct {
	Name         string   `json:"name"`
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	RedirectURIs []string `json:"redirect_uris"`
}

var slugRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// clientIDRegex keeps an imported client_id one URL path segment: it lands in
// admin API paths, so "/", "%" or the ids "." and ".." could steer a request
// elsewhere. Dots inside an id (com.example.ios) are fine.
var clientIDRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// errInvalidClientID marks a refused client_id, so callers can show why.
var errInvalidClientID = errors.New("invalid client_id")

// ValidateSlug checks that a slug matches the required format.
func ValidateSlug(slug string) error {
	if !slugRegex.MatchString(slug) {
		return fmt.Errorf("slug must match ^[a-z0-9][a-z0-9-]{0,62}$")
	}
	return nil
}

// --- Import response types ---

type importResponse struct {
	TenantID string           `json:"tenant_id"`
	Slug     string           `json:"slug"`
	Clients  []ClientImported `json:"clients,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
}

// --- Programmatic import ---

// errRollback marks a failed import that left a half-built tenant behind: a
// server error, whatever stopped the import.
var errRollback = errors.New("import rollback failed")

// ImportTenantConfig imports a full tenant configuration. If the tenant already
// exists (by slug), it returns the existing tenant ID with Skipped=true.
func ImportTenantConfig(tenantStore *Store, iamStore *iam.Store, mktStore *marketing.Store, cfg ImportConfig) (*ImportResult, error) {
	return importTenantConfig(tenantStore, iamStore, mktStore, cfg, newBreachBudget())
}

func importTenantConfig(tenantStore *Store, iamStore *iam.Store, mktStore *marketing.Store, cfg ImportConfig, budget *breachBudget) (*ImportResult, error) {
	if err := ValidateSlug(cfg.Slug); err != nil {
		return nil, err
	}

	existing, err := tenantStore.GetBySlug(cfg.Slug)
	if err == nil {
		return &ImportResult{TenantID: existing.ID, Skipped: true}, nil
	}

	// Merge admin field into users list for unified processing.
	users := mergeAdminAndUsers(cfg.Admin, cfg.Users)
	if err := validateUsers(users); err != nil {
		return nil, err
	}
	if err := validateClientIDs(cfg.Clients); err != nil {
		return nil, err
	}
	if err := budget.check(iamStore.PasswordBreached, users); err != nil {
		return nil, err
	}

	smtp := SMTPConfig{}
	if cfg.SMTP != nil {
		smtp = *cfg.SMTP
		// A migration export seals the SMTP password; unseal it back to plaintext
		// before CreateWithSMTP re-encrypts it at rest.
		plain, err := unsealExportSecret(sealSMTPPassword, smtp.Password, smtp.sealContext()...)
		if err != nil {
			return nil, fmt.Errorf("unseal smtp password: %w", err)
		}
		smtp.Password = plain
	}
	tn, err := tenantStore.CreateWithSMTP(cfg.Slug, cfg.Name, smtp)
	if err != nil {
		return nil, err
	}

	// Compensating rollback. The tenant, iam and marketing stores share one
	// *sql.DB pool, so a single sql.Tx cannot span them. We run the whole
	// population below and, on ANY failure, purge everything the import created
	// (Delete covers every tenant-scoped table) so no partial tenant remains —
	// the same end state as a rolled-back transaction. A retry then starts from a
	// clean slate instead of "succeeding" via the already-exists short-circuit
	// against a half-built tenant.
	result, err := func() (*ImportResult, error) {
		if cfg.RegistrationEnabled {
			tenantStore.UpdateRegistrationEnabled(tn.ID, true)
		}
		if cfg.Branding != nil {
			set, logo, err := cfg.Branding.decode()
			if err != nil {
				return nil, err
			}
			if _, err := tenantStore.UpdateBranding(tn.ID, set); err != nil {
				return nil, err
			}
			if logo != nil {
				if _, err := tenantStore.SetLogo(tn.ID, logo, cfg.Branding.LogoType); err != nil {
					return nil, err
				}
			}
		}

		scopedIAM := iamStore.ForTenant(tn.ID)
		scopedMkt := mktStore.ForTenant(tn.ID)

		for _, u := range users {
			if u.Role == "member" {
				u.Role = "user" // legacy alias, see validRoles
			}
			if u.PasswordHash != "" || u.Password == "" {
				// Migration mode: insert with pre-hashed password. The export seals
				// the hash, so unseal it before storing. A user with neither
				// (default export) gets an empty hash like a federated user: no
				// password sign-in until a password reset sets one.
				hash, err := unsealExportSecret(sealPasswordHash, u.PasswordHash, u.sealContext())
				if err != nil {
					return nil, fmt.Errorf("unseal password hash for %s: %w", u.Email, err)
				}
				if _, err := scopedIAM.CreateUserWithHash(u.Email, hash, u.Name, u.Role); err != nil {
					return nil, err
				}
			} else if u.Role == "admin" {
				if err := scopedIAM.SeedAdmin(u.Email, u.Password, u.Name); err != nil {
					return nil, err
				}
			} else {
				// Non-admin: iam's CreateUser assigns the canonical "user" role.
				if _, err := scopedIAM.CreateUser(u.Email, u.Password, u.Name); err != nil {
					return nil, err
				}
			}
			if err := scopedIAM.SetEmailVerified(u.Email, u.emailVerified()); err != nil {
				return nil, err
			}
			if err := importTwoFactor(scopedIAM, u); err != nil {
				return nil, err
			}
		}

		for _, c := range cfg.Clients {
			if c.Name == "" || len(c.Name) > 200 {
				return nil, fmt.Errorf("client name must be 1-200 characters: %q", c.Name)
			}
			if c.Public && (c.Secret != "" || c.SecretHash != "") {
				return nil, fmt.Errorf("public client %q cannot carry a secret", c.Name)
			}
			if err := iam.CheckAPIKeyScopes(false, c.APIKeyScopes); err != nil {
				return nil, fmt.Errorf("client %q: %w", c.Name, err)
			}
			for _, uri := range slices.Concat(c.RedirectURIs, c.PostLogoutRedirectURIs) {
				if !iam.ValidRedirectTarget(uri) {
					return nil, fmt.Errorf("invalid redirect URI for client %q: %s", c.Name, uri)
				}
			}
		}

		var warnings []string
		var clients []ClientImported
		for _, c := range cfg.Clients {
			client := &iam.Client{
				ID:                     c.ClientID,
				Name:                   c.Name,
				RedirectURIs:           c.RedirectURIs,
				PostLogoutRedirectURIs: c.PostLogoutRedirectURIs,
				Public:                 c.Public,
				CanUseAdminAPI:         c.CanUseAdminAPI && !c.Public,
			}
			if c.CanUseAdminAPI && c.Public {
				warnings = append(warnings, fmt.Sprintf("dropped can_use_admin_api from public client %q: only confidential clients get service tokens", c.Name))
			}
			if !c.Public {
				client.APIKeyScopes = c.APIKeyScopes
			} else if len(c.APIKeyScopes) > 0 {
				warnings = append(warnings, fmt.Sprintf("dropped api_key_scopes from public client %q: only confidential clients can check API keys", c.Name))
			}
			var secret string
			var err error
			if c.Public && c.ClientID != "" {
				// Public client with a known ID: no secret to keep or mint.
				err = scopedIAM.CreateClientWithID(client)
			} else if c.ClientID != "" && c.SecretHash != "" {
				// Migration mode: preserve client ID and secret hash. The export
				// seals the hash, so unseal it before storing.
				if client.SecretHash, err = unsealExportSecret(sealSecretHash, c.SecretHash, c.ClientID); err != nil {
					return nil, fmt.Errorf("unseal client secret hash for %s: %w", c.Name, err)
				}
				err = scopedIAM.CreateClientWithID(client)
			} else if c.ClientID != "" && c.Secret != "" {
				// Seed mode with known credentials: hash the plaintext secret.
				var hash []byte
				if hash, err = bcrypt.GenerateFromPassword([]byte(c.Secret), bcrypt.DefaultCost); err != nil {
					return nil, err
				}
				client.SecretHash = string(hash)
				err = scopedIAM.CreateClientWithID(client)
			} else if c.ClientID != "" {
				// Fixed ID mode: generate a new secret for this known client ID.
				secret, err = scopedIAM.CreateClientWithIDAndNewSecret(client)
			} else {
				secret, err = scopedIAM.AddClient(client)
			}
			if err != nil {
				return nil, err
			}
			clients = append(clients, ClientImported{
				Name:         client.Name,
				ClientID:     client.ID,
				ClientSecret: secret,
				RedirectURIs: client.RedirectURIs,
			})
			// An imported tenant is never the platform tenant, the only tenant where
			// the capability takes effect, so drop the flag and report it.
			if c.CanCreateTenants {
				warnings = append(warnings, fmt.Sprintf("dropped can_create_tenants from client %q (%s): imported tenants cannot create tenants", c.Name, client.ID))
			}
		}

		segmentMap := map[string]string{}
		for _, s := range cfg.Segments {
			seg, err := scopedMkt.CreateSegment(s.Name, s.Description)
			if err != nil {
				return nil, err
			}
			segmentMap[s.Name] = seg.ID
		}

		contactEmailToID := map[string]string{}
		for _, c := range cfg.Contacts {
			if !iam.EmailRegex.MatchString(c.Email) || len(c.Email) > 254 {
				warnings = append(warnings, fmt.Sprintf("skipped contact with invalid email: %s", c.Email))
				continue
			}
			if c.Name == "" || len(c.Name) > 200 {
				warnings = append(warnings, fmt.Sprintf("skipped contact with invalid name: %q", c.Name))
				continue
			}
			if err := marketing.ValidateContactAttributes(c.Attributes); err != nil {
				warnings = append(warnings, fmt.Sprintf("skipped contact %s: %v", c.Email, err))
				continue
			}
			var contact *marketing.Contact
			var err error
			if c.Unsubscribed != nil || c.ConsentAt != nil || c.CreatedAt != nil || c.InviteToken != nil {
				// Migration mode: preserve all fields.
				unsub := false
				if c.Unsubscribed != nil {
					unsub = *c.Unsubscribed
				}
				consentAt := time.Now().UTC()
				if c.ConsentAt != nil {
					consentAt = *c.ConsentAt
				}
				createdAt := time.Now().UTC()
				if c.CreatedAt != nil {
					createdAt = *c.CreatedAt
				}
				contact, err = scopedMkt.CreateContactFull(c.Email, c.Name, c.ConsentSource, unsub, consentAt, createdAt, c.InviteToken, c.Attributes)
			} else {
				contact, err = scopedMkt.CreateContactWithAttributes(c.Email, c.Name, c.ConsentSource, c.Attributes)
			}
			if err != nil {
				return nil, err
			}
			contactEmailToID[c.Email] = contact.ID
			for _, segName := range c.Segments {
				if segID, ok := segmentMap[segName]; ok {
					if err := scopedMkt.AddContactToSegment(contact.ID, segID); err != nil {
						return nil, err
					}
				}
			}
		}

		// Create Mails
		mailSlugToID := map[string]string{}
		for _, m := range cfg.Mails {
			mail, err := scopedMkt.CreateMail(m.Slug, m.Subject, m.HTMLBody, m.FromName, m.FromEmail, m.AttachmentIDs)
			if err != nil {
				return nil, fmt.Errorf("create mail %q: %w", m.Slug, err)
			}
			mailSlugToID[m.Slug] = mail.ID
		}

		// Double-opt-in settings name mails, so they follow the mails. An
		// invalid setting fails the import rather than run single opt-in.
		for _, sc := range cfg.Segments {
			if sc.ConfirmMailSlug == "" && sc.ConfirmLocale == "" && sc.ConfirmPageURL == "" {
				continue
			}
			locale := sc.ConfirmLocale
			if locale == "" {
				locale = marketing.DefaultConfirmLocale
			}
			confirm := marketing.ConfirmSettings{MailSlug: sc.ConfirmMailSlug, Locale: locale, PageURL: sc.ConfirmPageURL}
			if err := scopedMkt.SetSegmentConfirm(segmentMap[sc.Name], confirm); err != nil {
				return nil, fmt.Errorf("segment %q: %w", sc.Name, err)
			}
		}

		for _, c := range cfg.Campaigns {
			if !validCampaignStatuses[c.Status] {
				return nil, fmt.Errorf("invalid campaign status %q", c.Status)
			}
			var segIDs []string
			for _, segName := range c.Segments {
				if segID, ok := segmentMap[segName]; ok {
					segIDs = append(segIDs, segID)
				}
			}

			// Resolve mail_id from MailSlug or create from legacy content fields
			mailID := mailSlugToID[c.MailSlug]
			if mailID == "" && c.MailSlug != "" {
				// Try to find by slug (may have been created earlier)
				m, err := scopedMkt.GetMailBySlug(c.MailSlug)
				if err != nil {
					return nil, fmt.Errorf("mail slug %q not found for campaign", c.MailSlug)
				}
				mailID = m.ID
			}
			if mailID == "" && c.Subject != "" {
				// Backward compat: old export with inline content fields — create a Mail on the fly
				slug := strings.ToLower(strings.ReplaceAll(c.Subject, " ", "-"))
				slug = strings.Map(func(r rune) rune {
					if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
						return r
					}
					return -1
				}, slug)
				if slug == "" {
					slug = "untitled"
				}
				if len(slug) > 64 {
					slug = slug[:64]
				}
				// Deduplicate slug
				base := slug
				for suffix := 2; mailSlugToID[slug] != ""; suffix++ {
					slug = fmt.Sprintf("%s-%d", base, suffix)
				}
				mail, err := scopedMkt.CreateMail(slug, c.Subject, c.HTMLBody, c.FromName, c.FromEmail, nil)
				if err != nil {
					return nil, fmt.Errorf("create mail from legacy campaign: %w", err)
				}
				mailID = mail.ID
				mailSlugToID[slug] = mailID
			}
			if mailID == "" {
				return nil, fmt.Errorf("campaign has no mail_slug and no content fields")
			}

			if c.Status != "" || c.SentAt != nil || c.CreatedAt != nil {
				status := c.Status
				if status == "" {
					status = "draft"
				}
				createdAt := time.Now().UTC()
				if c.CreatedAt != nil {
					createdAt = *c.CreatedAt
				}
				// Build snapshot for sent campaigns
				var snapshot *marketing.Mail
				if status == "sent" {
					m, err := scopedMkt.GetMailByID(mailID)
					if err == nil {
						snapshot = m
					}
				}
				campaign, err := scopedMkt.CreateCampaignFull(mailID, status, c.SentAt, createdAt, segIDs, snapshot)
				if err != nil {
					return nil, err
				}
				for _, r := range c.Recipients {
					contactID, ok := contactEmailToID[r.ContactEmail]
					if !ok {
						contact, err := scopedMkt.GetContactByEmail(r.ContactEmail)
						if err != nil {
							return nil, fmt.Errorf("recipient contact %q not found", r.ContactEmail)
						}
						contactID = contact.ID
					}
					if err := scopedMkt.CreateCampaignRecipient(campaign.ID, contactID, r.Status, r.ErrorMessage, r.SentAt, r.OpenedAt); err != nil {
						return nil, err
					}
				}
			} else {
				if _, err := scopedMkt.CreateCampaign(mailID, segIDs); err != nil {
					return nil, err
				}
			}
		}

		return &ImportResult{TenantID: tn.ID, Clients: clients, Warnings: warnings}, nil
	}()
	if err != nil {
		// Compensating rollback: a failed purge leaves a half-built tenant
		// whose slug makes a retry short-circuit as "already exists", so a
		// rollback failure must be loud and travel with the import error.
		if delErr := tenantStore.Delete(tn.ID); delErr != nil {
			log.Printf("[tenant.import] rollback delete failed for tenant %s (%s): %v", tn.ID, tn.Slug, delErr)
			return nil, fmt.Errorf("%w: %v; import error: %v", errRollback, delErr, err)
		}
		return nil, err
	}
	return result, nil
}

// hasPlainPassword reports whether the import sets a password from plaintext.
func (u UserConfig) hasPlainPassword() bool {
	return u.PasswordHash == "" && u.Password != ""
}

// validRoles are the allowed values for UserConfig.Role. The canonical roles are
// the iam values "user" and "admin" (see backend/iam/store.go), so an exported
// tenant — whose users carry role "user" — re-imports cleanly. "member" is still
// accepted as a legacy alias and normalized to "user" on import.
var validRoles = map[string]bool{"admin": true, "user": true, "member": true}

var validCampaignStatuses = map[string]bool{"draft": true, "sending": true, "sent": true, "failed": true, "": true}

// isPasswordError reports a refused password. Its message names the user and
// the rule, never the password, so it may answer the caller.
func isPasswordError(err error) bool {
	var pe *iam.PasswordError
	return errors.As(err, &pe)
}

// validateClientIDs refuses a client_id outside clientIDRegex, and the ids
// "." and "..". An empty one is fine: the import then mints a UUID.
func validateClientIDs(clients []ClientConfig) error {
	for _, c := range clients {
		id := c.ClientID
		if id != "" && (!clientIDRegex.MatchString(id) || id == "." || id == "..") {
			return fmt.Errorf("%w for client %q: 1-128 letters, digits, '.', '-' or '_', and not \".\" or \"..\"", errInvalidClientID, c.Name)
		}
	}
	return nil
}

// validateUsers checks emails, names, roles and plaintext password length.
func validateUsers(users []UserConfig) error {
	seen := map[string]bool{}
	for _, u := range users {
		lower := strings.ToLower(u.Email)
		if seen[lower] {
			return fmt.Errorf("duplicate email in users: %s", u.Email)
		}
		seen[lower] = true
		if !iam.EmailRegex.MatchString(u.Email) || len(u.Email) > 254 {
			return fmt.Errorf("invalid email format for user: %s", u.Email)
		}
		if u.Name == "" || len(u.Name) > 200 {
			return fmt.Errorf("user name must be 1-200 characters: %q", u.Name)
		}
		if !validRoles[u.Role] {
			return fmt.Errorf("invalid role %q for user %s, must be admin or user", u.Role, u.Email)
		}
		if u.hasPlainPassword() {
			if err := iam.CheckPasswordLength(u.Password, u.Role); err != nil {
				return fmt.Errorf("user %s: %w", u.Email, err)
			}
		}
	}
	return nil
}

// importBreachBudget bounds the time one import request waits for the breach
// check; the rest of a long list is then imported unchecked, like during an
// outage.
const importBreachBudget = 10 * time.Second

// breachBudget is what one import request, single or batch, may still wait
// for the breach check. An outage ends it, so a batch pays one timeout, not one
// per tenant: its answer carries client secrets that are shown only once and
// must beat the server's write timeout. Other import work costs no budget.
type breachBudget struct {
	left time.Duration
}

func newBreachBudget() *breachBudget {
	return &breachBudget{left: importBreachBudget}
}

// check refuses plaintext passwords from known breaches
// (PASSWORD_BREACH_CHECK); breached is iam.Store.PasswordBreached.
func (b *breachBudget) check(breached func(string) (bool, error), users []UserConfig) error {
	for _, u := range users {
		if b.left <= 0 {
			return nil
		}
		if !u.hasPlainPassword() {
			continue
		}
		start := time.Now()
		hit, err := breached(u.Password)
		b.left -= time.Since(start)
		if err != nil {
			b.left = 0
		} else if b.left <= 0 {
			err = errors.New("time budget used up")
		}
		if err != nil {
			log.Printf("[tenant.import] breach check skipped for the remaining users, passwords accepted: %v", err)
		}
		if hit {
			return fmt.Errorf("user %s: %w", u.Email, iam.ErrPasswordBreached)
		}
	}
	return nil
}

// mergeAdminAndUsers combines the legacy admin field with the users array.
// If the admin email already appears in users, the existing entry is promoted to admin.
// Otherwise the admin is prepended with role=admin.
func mergeAdminAndUsers(admin *AdminConfig, users []UserConfig) []UserConfig {
	if admin == nil || admin.Email == "" {
		return users
	}

	lowerAdmin := strings.ToLower(admin.Email)
	for i, u := range users {
		if strings.ToLower(u.Email) == lowerAdmin {
			users[i].Role = "admin"
			if admin.Password != "" && users[i].Password == "" {
				users[i].Password = admin.Password
			}
			return users
		}
	}

	name := "Admin"
	return append([]UserConfig{{
		Email:    admin.Email,
		Password: admin.Password,
		Name:     name,
		Role:     "admin",
	}}, users...)
}

// --- HTTP handler ---

type ExportImportHandler struct {
	tenantStore      *Store
	iamStore         *iam.Store
	mktStore         *marketing.Store
	registry         *iam.TokenRegistry
	PlatformTenantID string
	AuditLog         *audit.Log
}

func NewExportImportHandler(tenantStore *Store, iamStore *iam.Store, mktStore *marketing.Store, registry *iam.TokenRegistry, platformTenantID string) *ExportImportHandler {
	return &ExportImportHandler{
		tenantStore:      tenantStore,
		iamStore:         iamStore,
		mktStore:         mktStore,
		registry:         registry,
		PlatformTenantID: platformTenantID,
	}
}

// listOrCreateRequest is the JSON body for POST /admin/tenants.
type listOrCreateRequest struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// auditTenant records a platform operation on a tenant in the platform
// tenant's log.
func (h *ExportImportHandler) auditTenant(admin *iam.User, action audit.Action, slug, id, detail string) {
	if h.AuditLog == nil {
		return
	}
	if err := h.AuditLog.Record(audit.Entry{
		TenantID: h.PlatformTenantID, Actor: admin.ActorName(), ActorID: admin.ID,
		Action: action, Target: slug, TargetID: id,
		Result: audit.ResultSuccess, Detail: detail,
	}); err != nil {
		log.Printf("audit %s: %v", action, err)
	}
}

// ListOrCreate handles GET and POST /admin/tenants. Listing is platform-admin
// only: a tenant:create service token may create tenants but never read the
// directory with every tenant's SMTP settings (#432, rule from #228).
func (h *ExportImportHandler) ListOrCreate(w http.ResponseWriter, r *http.Request) {
	check := iam.CheckPlatformAdminOrTenantCreator
	if r.Method == http.MethodGet {
		check = iam.CheckAdminCrossTenant
	}
	admin, ok := check(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		tenants, err := h.tenantStore.List()
		if err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to list tenants")
			return
		}
		for i := range tenants {
			tenants[i].SMTP.Password = ""
		}
		iam.WriteList(w, tenants)
	case http.MethodPost:
		var req listOrCreateRequest
		if !iam.DecodeJSON(w, r, &req) {
			return
		}
		if req.Slug == "" {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "slug required")
			return
		}
		if err := ValidateSlug(req.Slug); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if req.Name == "" {
			req.Name = req.Slug
		}
		t, err := h.tenantStore.Create(req.Slug, req.Name)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				iam.WriteError(w, http.StatusConflict, "conflict", "tenant slug already exists")
				return
			}
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to create tenant")
			return
		}
		h.auditTenant(admin, audit.ActionTenantCreate, t.Slug, t.ID, "")
		iam.WriteJSON(w, http.StatusCreated, t)
	default:
		iam.MethodNotAllowed(w)
	}
}

// Import handles POST /admin/tenants/import.
func (h *ExportImportHandler) Import(w http.ResponseWriter, r *http.Request) {
	admin, ok := iam.CheckPlatformAdminOrTenantCreator(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}

	var cfg ImportConfig
	if !iam.DecodeJSON(w, r, &cfg) {
		return
	}

	if cfg.Slug == "" {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "slug required")
		return
	}

	if err := ValidateSlug(cfg.Slug); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid slug format")
		return
	}

	merged := mergeAdminAndUsers(cfg.Admin, cfg.Users)
	if err := validateUsers(merged); err != nil {
		msg := "invalid user configuration"
		if isPasswordError(err) {
			msg = err.Error()
		}
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if err := validateClientIDs(cfg.Clients); err != nil {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if cfg.Branding != nil {
		if _, _, err := cfg.Branding.decode(); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}

	result, err := ImportTenantConfig(h.tenantStore, h.iamStore, h.mktStore, cfg)
	if err != nil {
		if errors.Is(err, errRollback) {
			log.Printf("[tenant.import] slug=%q: %q", cfg.Slug, err)
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to import tenant; a partial tenant remains, delete it before a retry")
			return
		}
		if errors.Is(err, errSealed) || isPasswordError(err) {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if strings.Contains(err.Error(), "UNIQUE constraint failed: tenants.slug") {
			iam.WriteError(w, http.StatusConflict, "conflict", "tenant slug already exists")
			return
		}
		log.Printf("[tenant.import] slug=%q: %q", cfg.Slug, err)
		if strings.Contains(err.Error(), "UNIQUE constraint failed: clients.id") {
			iam.WriteError(w, http.StatusConflict, "conflict", "a client_id in the import is already in use on this instance or listed twice")
			return
		}
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to import tenant")
		return
	}
	if result.Skipped {
		iam.WriteError(w, http.StatusConflict, "conflict", "tenant slug already exists")
		return
	}

	h.auditTenant(admin, audit.ActionTenantImport, cfg.Slug, result.TenantID, "")

	iam.WriteJSON(w, http.StatusCreated, importResponse{
		TenantID: result.TenantID,
		Slug:     cfg.Slug,
		Clients:  result.Clients,
		Warnings: result.Warnings,
	})
}

// --- Update tenant ---

// updateTenantRequest is the JSON body for PUT /admin/tenants/{id}.
type updateTenantRequest struct {
	Name                *string         `json:"name,omitempty"`
	RegistrationEnabled *bool           `json:"registration_enabled,omitempty"`
	SMTP                json.RawMessage `json:"smtp,omitempty"`
}

// updateSMTPInput uses pointers so an omitted field (nil) is distinguished from
// one explicitly set to "" (or 0). Omitted -> keep the stored value; present ->
// replace, with "" clearing the field. This makes the SMTP block a PATCH-style
// merge so a partial update can't wipe credentials it never touched. The keys
// carry the smtp_ prefix, as in GET and import (#471).
type updateSMTPInput struct {
	Host                  *string `json:"smtp_host"`
	Port                  *string `json:"smtp_port"`
	User                  *string `json:"smtp_user"`
	Password              *string `json:"smtp_password"`
	From                  *string `json:"smtp_from"`
	FromName              *string `json:"smtp_from_name"`
	TransactionalFrom     *string `json:"smtp_transactional_from"`
	TransactionalFromName *string `json:"smtp_transactional_from_name"`
	RateMS                *int    `json:"smtp_rate_ms"`
}

func (h *ExportImportHandler) handleUpdateTenant(w http.ResponseWriter, r *http.Request, admin *iam.User, id string) {
	cur, err := h.tenantStore.GetByID(id)
	if err != nil {
		iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
		return
	}

	var req updateTenantRequest
	if !iam.DecodeJSON(w, r, &req) {
		return
	}

	// Parse, merge and validate the SMTP block before any write, so a
	// rejected PUT changes nothing (#471). Unknown keys (the unprefixed ones
	// of old clients) fail instead of being ignored.
	var smtp SMTPConfig
	if req.SMTP != nil {
		var in updateSMTPInput
		dec := json.NewDecoder(bytes.NewReader(req.SMTP))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", "smtp: "+err.Error()+"; keys carry the smtp_ prefix")
			return
		}
		smtp = in.mergeInto(cur.SMTP)
		if err := ValidateSMTPSecurity(smtp); err != nil {
			iam.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}

	// Audits what was stored, also when a later write fails. Field names
	// only: the values include SMTP credentials.
	var changed []string
	defer func() {
		if len(changed) > 0 {
			h.auditTenant(admin, audit.ActionTenantUpdate, cur.Slug, id, strings.Join(changed, " "))
		}
	}()

	if req.Name != nil {
		if err := h.tenantStore.UpdateName(id, *req.Name); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to update tenant name")
			return
		}
		changed = append(changed, "name")
	}

	if req.RegistrationEnabled != nil {
		if err := h.tenantStore.UpdateRegistrationEnabled(id, *req.RegistrationEnabled); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to update registration setting")
			return
		}
		changed = append(changed, fmt.Sprintf("registration_enabled=%t", *req.RegistrationEnabled))
	}

	if req.SMTP != nil {
		if err := h.tenantStore.UpdateSMTP(id, smtp); err != nil {
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to update SMTP settings")
			return
		}
		changed = append(changed, "smtp")
	}

	// Return updated tenant with sanitized password
	t, err := h.tenantStore.GetByID(id)
	if err != nil {
		iam.WriteError(w, http.StatusInternalServerError, "server_error", "failed to load tenant")
		return
	}
	t.SMTP.Password = ""
	iam.WriteJSON(w, http.StatusOK, t)
}

// mergeInto overrides the stored config with the fields the request sent.
// Omitted fields keep their stored value, so a partial update can't blank
// host/port/user/from/rate. The password is stored encrypted and never
// round-trips: "" tells UpdateSMTP to keep it, a non-empty value replaces it.
// rate_ms 0 keeps the stored rate, so a default-zeroed form can't wipe it.
func (in *updateSMTPInput) mergeInto(cur SMTPConfig) SMTPConfig {
	smtp := cur
	smtp.Password = ""
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&smtp.Host, in.Host)
	set(&smtp.Port, in.Port)
	set(&smtp.User, in.User)
	set(&smtp.Password, in.Password)
	set(&smtp.From, in.From)
	set(&smtp.FromName, in.FromName)
	set(&smtp.TransactionalFrom, in.TransactionalFrom)
	set(&smtp.TransactionalFromName, in.TransactionalFromName)
	if in.RateMS != nil && *in.RateMS != 0 {
		smtp.RateMS = *in.RateMS
	}
	return smtp
}

// --- Batch import types ---

type batchImportEntry struct {
	TenantID string           `json:"tenant_id,omitempty"`
	Slug     string           `json:"slug"`
	Clients  []ClientImported `json:"clients,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
	Skipped  bool             `json:"skipped,omitempty"`
	Error    string           `json:"error,omitempty"`
}

// ImportBatch handles POST /admin/tenants/import-batch.
func (h *ExportImportHandler) ImportBatch(w http.ResponseWriter, r *http.Request) {
	admin, ok := iam.CheckPlatformAdminOrTenantCreator(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		iam.MethodNotAllowed(w)
		return
	}

	var configs []ImportConfig
	if !iam.DecodeJSON(w, r, &configs) {
		return
	}

	budget := newBreachBudget() // one for the whole batch
	results := make([]batchImportEntry, 0, len(configs))
	for _, cfg := range configs {
		entry := batchImportEntry{Slug: cfg.Slug}

		result, err := importTenantConfig(h.tenantStore, h.iamStore, h.mktStore, cfg, budget)
		if err != nil {
			entry.Error = "import failed"
			if errors.Is(err, errInvalidClientID) {
				entry.Error = err.Error()
			} else if isPasswordError(err) {
				// The caller learns whose password was refused, the log does not.
				entry.Error = err.Error()
				log.Printf("[tenant.import_batch] slug=%q: password refused", cfg.Slug)
			} else {
				log.Printf("[tenant.import_batch] slug=%q: %q", cfg.Slug, err)
			}
			results = append(results, entry)
			continue
		}
		if result.Skipped {
			// A tenant:create service token must not map slugs to internal
			// IDs; single import answers 409 without one.
			if admin.Role == "admin" {
				entry.TenantID = result.TenantID
			}
			entry.Skipped = true
			results = append(results, entry)
			continue
		}

		h.auditTenant(admin, audit.ActionTenantImport, cfg.Slug, result.TenantID, "batch")
		entry.TenantID = result.TenantID
		entry.Clients = result.Clients
		entry.Warnings = result.Warnings
		results = append(results, entry)
	}

	iam.WriteJSON(w, http.StatusCreated, results)
}

// ExportOrDelete handles /admin/tenants/{id} and /admin/tenants/{id}/export.
func (h *ExportImportHandler) ExportOrDelete(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/tenants/")

	if strings.HasSuffix(path, "/export") {
		h.handleExport(w, r, strings.TrimSuffix(path, "/export"))
		return
	}

	h.handleTenantByID(w, r, path)
}

func (h *ExportImportHandler) handleExport(w http.ResponseWriter, r *http.Request, tenantID string) {
	// Export stays strict: a human platform admin or a platform:admin client
	// (#35). A tenant:create token must never extract tenant data (#228).
	admin, ok := iam.CheckAdminCrossTenant(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		iam.MethodNotAllowed(w)
		return
	}
	if !iam.ValidUUID(tenantID) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid tenant id format")
		return
	}

	tn, err := h.tenantStore.GetByID(tenantID)
	if err != nil {
		iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
		return
	}

	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "seed"
	}
	migration := mode == "migration"

	scopedIAM := h.iamStore.ForTenant(tn.ID)
	scopedMkt := h.mktStore.ForTenant(tn.ID)

	export := map[string]interface{}{
		"slug":                 tn.Slug,
		"name":                 tn.Name,
		"registration_enabled": tn.RegistrationEnabled,
	}

	// SMTP config (only if configured)
	if tn.SMTP.Host != "" {
		smtpExport := map[string]interface{}{
			"smtp_host":      tn.SMTP.Host,
			"smtp_port":      tn.SMTP.Port,
			"smtp_user":      tn.SMTP.User,
			"smtp_from":      tn.SMTP.From,
			"smtp_from_name": tn.SMTP.FromName,
			"smtp_rate_ms":   tn.SMTP.RateMS,
		}
		if migration {
			sealed, err := sealExportSecret(sealSMTPPassword, tn.SMTP.Password, tn.SMTP.sealContext()...)
			if err != nil {
				iam.WriteError(w, http.StatusInternalServerError, "server_error", "seal smtp password")
				return
			}
			smtpExport["smtp_password"] = sealed
		}
		export["smtp"] = smtpExport
	}

	if b, err := h.tenantStore.GetBranding(tn.ID); err == nil && b.Version > 0 {
		bc := BrandingConfig{Settings: b.Settings}
		if logo, typ, err := h.tenantStore.GetLogo(tn.ID); err == nil {
			bc.LogoBase64, bc.LogoType = base64.StdEncoding.EncodeToString(logo), typ
		}
		export["branding"] = bc
	}

	// Users
	if migration {
		users, err := scopedIAM.ExportUsers()
		if err == nil && len(users) > 0 {
			var exportUsers []map[string]interface{}
			for _, u := range users {
				sealedHash, err := sealExportSecret(sealPasswordHash, u.PasswordHash, UserConfig{Email: u.Email}.sealContext())
				if err != nil {
					iam.WriteError(w, http.StatusInternalServerError, "server_error", "seal password hash")
					return
				}
				entry := map[string]interface{}{
					"email":          u.Email,
					"name":           u.Name,
					"role":           u.Role,
					"password_hash":  sealedHash,
					"email_verified": u.EmailVerified,
				}
				sealedTOTP, err := exportTwoFactor(scopedIAM, u.ID, u.Email)
				if err != nil {
					log.Printf("[tenant.export] two-factor tenant=%q: %v", tenantID, err)
					iam.WriteError(w, http.StatusInternalServerError, "server_error", "seal two-factor secret")
					return
				}
				if sealedTOTP != "" {
					entry["two_factor"] = sealedTOTP
				}
				exportUsers = append(exportUsers, entry)
				if u.Role == "admin" {
					if _, ok := export["admin"]; !ok {
						export["admin"] = map[string]string{"email": u.Email}
					}
				}
			}
			export["users"] = exportUsers
		}
	} else {
		users, err := scopedIAM.ListUsers()
		if err == nil && len(users) > 0 {
			var exportUsers []map[string]interface{}
			for _, u := range users {
				exportUsers = append(exportUsers, map[string]interface{}{
					"email":          u.Email,
					"name":           u.Name,
					"role":           u.Role,
					"email_verified": u.EmailVerified,
				})
				if u.Role == "admin" {
					if _, ok := export["admin"]; !ok {
						export["admin"] = map[string]string{"email": u.Email}
					}
				}
			}
			export["users"] = exportUsers
		}
	}

	// Clients
	if migration {
		clients, err := scopedIAM.ExportClients()
		if err == nil && len(clients) > 0 {
			var exportClients []map[string]interface{}
			for _, c := range clients {
				sealedSecret, err := sealExportSecret(sealSecretHash, c.SecretHash, c.ID)
				if err != nil {
					iam.WriteError(w, http.StatusInternalServerError, "server_error", "seal client secret")
					return
				}
				ec := map[string]interface{}{
					"client_id":     c.ID,
					"secret_hash":   sealedSecret,
					"name":          c.Name,
					"redirect_uris": c.RedirectURIs,
				}
				if c.Public {
					ec["public"] = true
				}
				if c.CanCreateTenants {
					ec["can_create_tenants"] = true
				}
				if c.CanUseAdminAPI {
					ec["can_use_admin_api"] = true
				}
				if len(c.PostLogoutRedirectURIs) > 0 {
					ec["post_logout_redirect_uris"] = c.PostLogoutRedirectURIs
				}
				if len(c.APIKeyScopes) > 0 {
					ec["api_key_scopes"] = c.APIKeyScopes
				}
				exportClients = append(exportClients, ec)
			}
			export["clients"] = exportClients
		}
	} else {
		clients, err := scopedIAM.ListClients()
		if err == nil && len(clients) > 0 {
			var exportClients []map[string]interface{}
			for _, c := range clients {
				ec := map[string]interface{}{
					"name":          c.Name,
					"redirect_uris": c.RedirectURIs,
				}
				if c.Public {
					ec["public"] = true
				}
				if c.CanCreateTenants {
					ec["can_create_tenants"] = true
				}
				if c.CanUseAdminAPI {
					ec["can_use_admin_api"] = true
				}
				if len(c.PostLogoutRedirectURIs) > 0 {
					ec["post_logout_redirect_uris"] = c.PostLogoutRedirectURIs
				}
				if len(c.APIKeyScopes) > 0 {
					ec["api_key_scopes"] = c.APIKeyScopes
				}
				exportClients = append(exportClients, ec)
			}
			export["clients"] = exportClients
		}
	}

	// Segments — build ID->name map
	segments, err := scopedMkt.ListSegments()
	segNameByID := map[string]string{}
	if err == nil && len(segments) > 0 {
		var exportSegments []map[string]string
		for _, s := range segments {
			segNameByID[s.ID] = s.Name
			es := map[string]string{
				"name":        s.Name,
				"description": s.Description,
			}
			if s.ConfirmMailSlug != "" {
				es["confirm_mail_slug"] = s.ConfirmMailSlug
			}
			if s.ConfirmLocale != marketing.DefaultConfirmLocale {
				es["confirm_locale"] = s.ConfirmLocale
			}
			if s.ConfirmPageURL != "" {
				es["confirm_page_url"] = s.ConfirmPageURL
			}
			exportSegments = append(exportSegments, es)
		}
		export["segments"] = exportSegments
	}

	// Contacts with segment names
	contacts, err := scopedMkt.ListContactsWithSegments()
	if err == nil && len(contacts) > 0 {
		var exportContacts []map[string]interface{}
		for _, c := range contacts {
			ec := map[string]interface{}{
				"email":          c.Email,
				"name":           c.Name,
				"consent_source": c.ConsentSource,
			}
			if migration {
				ec["unsubscribed"] = c.Unsubscribed
				ec["consent_at"] = c.ConsentAt
				ec["created_at"] = c.CreatedAt
				if c.InviteToken != nil {
					ec["invite_token"] = *c.InviteToken
				}
			}
			if len(c.Attributes) > 0 {
				ec["attributes"] = c.Attributes
			}
			if len(c.Segments) > 0 {
				var segNames []string
				for _, s := range c.Segments {
					segNames = append(segNames, s.Name)
				}
				ec["segments"] = segNames
			}
			exportContacts = append(exportContacts, ec)
		}
		export["contacts"] = exportContacts
	}

	// Mails
	mails, err := scopedMkt.ListMails()
	if err == nil && len(mails) > 0 {
		var exportMails []map[string]interface{}
		for _, m := range mails {
			em := map[string]interface{}{
				"slug":       m.Slug,
				"subject":    m.Subject,
				"html_body":  m.HTMLBody,
				"from_name":  m.FromName,
				"from_email": m.FromEmail,
			}
			if len(m.AttachmentIDs) > 0 {
				em["attachment_ids"] = m.AttachmentIDs
			}
			if migration {
				em["created_at"] = m.CreatedAt
			}
			exportMails = append(exportMails, em)
		}
		export["mails"] = exportMails
	}

	// Build mail ID -> slug map for campaign export
	mailSlugByID := map[string]string{}
	for _, m := range mails {
		mailSlugByID[m.ID] = m.Slug
	}

	// Campaigns
	campaignSummaries, err := scopedMkt.ListCampaigns()
	if err == nil && len(campaignSummaries) > 0 {
		var exportCampaigns []map[string]interface{}
		for _, cs := range campaignSummaries {
			if !migration && cs.Status != "draft" {
				continue
			}
			full, err := scopedMkt.GetCampaignByID(cs.ID)
			if err != nil {
				continue
			}
			ec := map[string]interface{}{
				"mail_slug": mailSlugByID[full.MailID],
			}
			if migration {
				ec["status"] = full.Status
				ec["created_at"] = full.CreatedAt
				if full.SentAt != nil {
					ec["sent_at"] = *full.SentAt
				}
				recipients, err := scopedMkt.GetCampaignRecipients(full.ID)
				if err == nil && len(recipients) > 0 {
					var exportRecipients []map[string]interface{}
					for _, r := range recipients {
						er := map[string]interface{}{
							"contact_email": r.ContactEmail,
							"status":        r.Status,
						}
						if r.ErrorMessage != "" {
							er["error_message"] = r.ErrorMessage
						}
						if r.SentAt != nil {
							er["sent_at"] = *r.SentAt
						}
						if r.OpenedAt != nil {
							er["opened_at"] = *r.OpenedAt
						}
						exportRecipients = append(exportRecipients, er)
					}
					ec["recipients"] = exportRecipients
				}
			}
			if len(full.SegmentIDs) > 0 {
				var segNames []string
				for _, segID := range full.SegmentIDs {
					if name, ok := segNameByID[segID]; ok {
						segNames = append(segNames, name)
					}
				}
				if len(segNames) > 0 {
					ec["segments"] = segNames
				}
			}
			exportCampaigns = append(exportCampaigns, ec)
		}
		if len(exportCampaigns) > 0 {
			export["campaigns"] = exportCampaigns
		}
	}

	h.auditTenant(admin, audit.ActionTenantExport, tn.Slug, tn.ID, "mode="+mode)

	iam.WriteJSON(w, http.StatusOK, export)
}

func (h *ExportImportHandler) handleTenantByID(w http.ResponseWriter, r *http.Request, id string) {
	// GET/PUT/DELETE on /admin/tenants/{id} need a platform admin: a human or
	// a platform:admin client (#35). A tenant:create token can create tenants
	// but never delete or read them (#228).
	admin, ok := iam.CheckAdminCrossTenant(h.registry, h.iamStore, h.PlatformTenantID, w, r)
	if !ok {
		return
	}

	if !iam.ValidUUID(id) {
		iam.WriteError(w, http.StatusBadRequest, "invalid_request", "invalid tenant id format")
		return
	}

	switch r.Method {
	case http.MethodGet:
		t, err := h.tenantStore.GetByID(id)
		if err != nil {
			iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
			return
		}
		// Sanitize: never expose SMTP password in API responses
		sanitized := *t
		sanitized.SMTP.Password = ""
		iam.WriteJSON(w, http.StatusOK, &sanitized)
	case http.MethodPut:
		h.handleUpdateTenant(w, r, admin, id)
	case http.MethodDelete:
		if id == h.PlatformTenantID {
			iam.WriteError(w, http.StatusConflict, "conflict", "the platform tenant cannot be deleted")
			return
		}
		slug, err := h.tenantStore.GetTenantSlug(id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("delete tenant %s: slug: %v", id, err)
		}
		if err := h.tenantStore.Delete(id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				iam.WriteError(w, http.StatusNotFound, "not_found", "tenant not found")
				return
			}
			log.Printf("delete tenant %s: %v", id, err)
			iam.WriteError(w, http.StatusInternalServerError, "server_error", "tenant delete failed")
			return
		}
		h.auditTenant(admin, audit.ActionTenantDelete, slug, id, "")
		iam.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		iam.MethodNotAllowed(w)
	}
}

// exportTwoFactor returns the user's active TOTP sealed for a migration
// export, "" when the user has none (#33).
func exportTwoFactor(store *iam.Store, userID, email string) (string, error) {
	tf, err := store.ExportTwoFactor(userID)
	if err != nil || tf == nil {
		return "", err
	}
	if encryptionKey == nil {
		return "", errors.New("no export key: the TOTP secret is never exported in plaintext")
	}
	b, err := json.Marshal(tf)
	if err != nil {
		return "", err
	}
	return sealExportSecret(sealTwoFactor, string(b), UserConfig{Email: email}.sealContext())
}

// importTwoFactor restores the TOTP a migration export carries for u, sealed
// under this instance's KEY_ENCRYPTION_KEY.
func importTwoFactor(store *iam.Store, u UserConfig) error {
	if u.TwoFactor == "" {
		return nil
	}
	plain, err := unsealExportSecret(sealTwoFactor, u.TwoFactor, u.sealContext())
	if err != nil {
		return fmt.Errorf("unseal two-factor secret for %s: %w", u.Email, err)
	}
	var tf iam.TwoFactorExport
	if err := json.Unmarshal([]byte(plain), &tf); err != nil {
		return fmt.Errorf("two-factor secret for %s: %w", u.Email, err)
	}
	user, err := store.GetUserByEmail(u.Email)
	if err != nil {
		return err
	}
	if err := store.ImportTwoFactor(user.ID, tf); err != nil {
		return fmt.Errorf("two-factor secret for %s: %w", u.Email, err)
	}
	return nil
}
