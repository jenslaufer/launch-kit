package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/csrf"

	"github.com/jenslaufer/launch-kit/iam"
	"github.com/jenslaufer/launch-kit/marketing"
	"github.com/jenslaufer/launch-kit/pathutil"
	"github.com/jenslaufer/launch-kit/suppression"
	"github.com/jenslaufer/launch-kit/tenant"
	_ "modernc.org/sqlite"
)

// csrfExemptPaths lists paths that bypass CSRF validation.
// Credential forms (login, register, authorize) and email-link flows
// (activate, unsubscribe, reset-password) submit from contexts without a
// prior matching CSRF cookie — the OIDC /authorize endpoint in particular
// renders a plain HTML form with no hidden token field. /authorize,
// /logout, /two-factor and /api-keys check their own double-submit form token
// instead. Cross-origin lead
// capture and the public lead confirm are exempt because their pages are on
// a different domain. /revoke and /introspect authenticate the client like
// /token (RFC 7009: HTTP Basic or client_id), never by cookie (#477).
var csrfExemptPaths = []string{
	"/login", "/register", "/token", "/revoke", "/authorize", "/logout",
	"/forgot-password", "/reset-password/", "/verify-email/",
	"/activate/", "/unsubscribe/", "/confirm/", "/two-factor",
	"/api-keys", "/introspect",
	"/public/lead-capture", publicConfirmPath,
}

// warnIfProxyMisconfigured logs a prominent startup WARNING when the deployment
// looks proxied (https issuer) but TRUSTED_PROXIES is empty — the exact
// configuration that collapses the per-IP rate limiter into ONE global bucket
// per path, letting a single client exhaust /token and /login limits
// platform-wide. It only warns, never fails: a direct-exposure https deployment
// where clients reach the backend without a proxy is legitimate and correctly
// leaves TRUSTED_PROXIES unset.
// csrfGuard checks the double-submit token only for requests that carry the
// SSO session cookie — the one ambient credential a browser sends (#477).
func csrfGuard() func(http.Handler) http.Handler {
	return csrf.Guard(iam.SessionCookie, csrfExemptPaths...)
}

func warnIfProxyMisconfigured(issuer, trustedProxies string) {
	if strings.TrimSpace(trustedProxies) != "" {
		return
	}
	if !strings.HasPrefix(strings.ToLower(issuer), "https://") {
		return
	}
	log.Printf("WARNING: ISSUER_URL is https but TRUSTED_PROXIES is empty. Behind a reverse proxy the per-IP rate limiter collapses to ONE global bucket per path — a single client can exhaust /token and /login limits for the whole platform. Set TRUSTED_PROXIES to the proxy hop IPs/CIDRs. Ignore this only if clients reach the backend directly.")
}

func main() {
	// Break-glass: `/app/launch-kit two-factor-reset --tenant <slug> --email
	// <address>` (#33). Without a subcommand the server starts as before.
	if len(os.Args) > 1 && os.Args[1] == "two-factor-reset" {
		os.Exit(runTwoFactorReset(os.Args[2:], os.Stdout, os.Stderr))
	}

	port := envOr("PORT", "8080")
	issuer := envOr("ISSUER_URL", "http://localhost:8080")
	corsOrigins := envOr("CORS_ORIGINS", "")
	adminEmail := os.Getenv("ADMIN_EMAIL")
	adminPassword := os.Getenv("ADMIN_PASSWORD")
	defaultTenantSlug := os.Getenv("DEFAULT_TENANT")

	devMode := os.Getenv("DEV_MODE") != ""
	signingKeyHex := os.Getenv("SIGNING_KEY")
	smtpKeyHex := os.Getenv("SMTP_ENCRYPTION_KEY")
	keyEncryptionKey := os.Getenv("KEY_ENCRYPTION_KEY")

	if err := validateStartupConfig(startupConfig{
		CORSOrigins:       corsOrigins,
		AdminPassword:     adminPassword,
		SigningKey:        signingKeyHex,
		SMTPEncryptionKey: smtpKeyHex,
		KeyEncryptionKey:  keyEncryptionKey,
		DevMode:           devMode,
	}); err != nil {
		log.Fatalf("startup config: %v", err)
	}
	if w := sharedKeyWarning(startupConfig{SigningKey: signingKeyHex, SMTPEncryptionKey: smtpKeyHex, KeyEncryptionKey: keyEncryptionKey}); w != "" {
		log.Println(w)
	}
	rateLimits, err := authRateLimits()
	if err != nil {
		log.Fatalf("startup config: %v", err)
	}
	leadCapHourly, err := leadCaptureTenantHourly()
	if err != nil {
		log.Fatalf("startup config: %v", err)
	}
	sessionTTL, err := ssoSessionTTL()
	if err != nil {
		log.Fatalf("startup config: %v", err)
	}
	twoFactor, err := envSwitch("TWO_FACTOR_ENABLED")
	if err == nil {
		err = checkTwoFactorConfig(twoFactor, keyEncryptionKey)
	}
	if err != nil {
		log.Fatalf("startup config: %v", err)
	}
	breachCheck, err := envSwitch("PASSWORD_BREACH_CHECK")
	if err != nil {
		log.Fatalf("startup config: %v", err)
	}
	if w := shortAdminPasswordWarning(adminPassword); w != "" {
		log.Println(w)
	}

	db, err := openDB(envOr("DATABASE_PATH", "launch-kit.db"))
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer db.Close()

	// SMTP password encryption key (hex-encoded 32-byte AES-256 key). The
	// startup guard already refused an empty key outside DEV_MODE.
	if smtpKeyHex != "" {
		key, err := hex.DecodeString(smtpKeyHex)
		if err != nil {
			log.Fatalf("SMTP_ENCRYPTION_KEY: invalid hex: %v", err)
		}
		if err := tenant.SetEncryptionKey(key); err != nil {
			log.Fatalf("SMTP_ENCRYPTION_KEY: %v", err)
		}
		log.Println("SMTP password encryption enabled")
		// Key rotation: SMTP_ENCRYPTION_KEY_PREVIOUS holds the old key until
		// every stored password is re-encrypted under the new one.
		if prevHex := os.Getenv("SMTP_ENCRYPTION_KEY_PREVIOUS"); prevHex != "" {
			prev, err := hex.DecodeString(prevHex)
			if err != nil {
				log.Fatalf("SMTP_ENCRYPTION_KEY_PREVIOUS: invalid hex: %v", err)
			}
			if err := tenant.SetPreviousEncryptionKey(prev); err != nil {
				log.Fatalf("SMTP_ENCRYPTION_KEY_PREVIOUS: %v", err)
			}
			rr, err := tenant.RotateSMTPPasswords(db)
			if err != nil {
				log.Fatalf("SMTP key rotation: %v", err)
			}
			if rr.Rotated == 0 && rr.Current == 0 && rr.Unreadable > 0 {
				log.Fatalf("SMTP key rotation: neither SMTP_ENCRYPTION_KEY nor SMTP_ENCRYPTION_KEY_PREVIOUS opens any of the %d stored SMTP passwords; SMTP_ENCRYPTION_KEY_PREVIOUS is probably not the old key. Nothing was changed.", rr.Unreadable)
			}
			log.Printf("SMTP key rotation: %d re-encrypted, %d already current, %d unreadable; remove SMTP_ENCRYPTION_KEY_PREVIOUS once unreadable matches the count from before the rotation (normally 0)", rr.Rotated, rr.Current, rr.Unreadable)
		}
		// Runs here, not in migrate(): openDB migrates before the key is set.
		r, err := tenant.EncryptLegacySMTPPasswords(db)
		if err != nil {
			log.Fatalf("SMTP password migration: %v", err)
		}
		if r.Encrypted > 0 {
			log.Printf("Encrypted %d legacy SMTP passwords", r.Encrypted)
		}
		if r.Skipped > 0 {
			log.Printf("WARNING: left %d legacy SMTP passwords unchanged: old ciphertext SMTP_ENCRYPTION_KEY cannot decrypt, or base64-looking plaintext that stays unencrypted until re-entered", r.Skipped)
		}
		if r.Unreadable > 0 {
			log.Printf("WARNING: SMTP_ENCRYPTION_KEY cannot decrypt %d stored SMTP passwords; those tenants cannot send until the password is re-entered", r.Unreadable)
		}
	} else {
		log.Println("WARNING: SMTP_ENCRYPTION_KEY unset in DEV_MODE, tenant SMTP passwords are stored in plaintext and exports are not sealed")
	}

	// Signing key root (hex-encoded 32 bytes) — independent lifecycle from
	// SMTP_ENCRYPTION_KEY so click-tracking and Google-login state signatures
	// cannot silently fail-open when SMTP encryption is not configured.
	// In dev mode, generate an ephemeral key so local flows keep working.
	var signingKey []byte
	if signingKeyHex != "" {
		k, err := hex.DecodeString(signingKeyHex)
		if err != nil {
			log.Fatalf("SIGNING_KEY: invalid hex: %v", err)
		}
		if len(k) != 32 {
			log.Fatalf("SIGNING_KEY: must decode to 32 bytes, got %d", len(k))
		}
		signingKey = k
	} else if devMode {
		signingKey = make([]byte, 32)
		if _, err := rand.Read(signingKey); err != nil {
			log.Fatalf("SIGNING_KEY: failed to generate dev fallback: %v", err)
		}
		log.Println("WARNING: SIGNING_KEY unset in DEV_MODE, using ephemeral random key (signatures will not survive restart)")
	}

	// Derive a separate click-tracking signing key with domain separation, so
	// click URLs can be HMAC-signed with an independent subkey.
	marketing.SetClickSigningKey(subkey("marketing-click-signing-v1", signingKey))
	log.Println("Marketing click-tracking signature verification enabled")

	// Derive the Google-login state-signing key from the same root, with a
	// distinct domain-separation label so it can never collide with the
	// click-signing key.
	iam.SetFederationStateKey(subkey("iam-federation-state-v1", signingKey))

	// The login CSRF token is signed with its own subkey, so only tokens this
	// server issued pass the hosted login and logout confirm forms (#360).
	iam.SetLoginCSRFKey(subkey("iam-login-csrf-v1", signingKey))

	tenantStore := tenant.NewStore(db)
	iamStore := iam.NewStore(db)
	// Signing keys at rest (#435). Set before any ForTenant copy and before the
	// first key load; the startup guard refused a missing key outside DEV_MODE.
	if keyEncryptionKey != "" {
		iamStore.SetEncryptionKey(keyEncryptionKey)
		n, err := iamStore.EncryptPlaintextRSAKeys()
		if err != nil {
			log.Fatalf("signing key encryption: %v", err)
		}
		log.Printf("Signing key encryption enabled (encrypted %d plaintext keys)", n)
	} else {
		log.Println("WARNING: KEY_ENCRYPTION_KEY unset in DEV_MODE, RSA signing keys are stored in plaintext")
	}
	marketingStore := marketing.NewStore(db)

	// Resolve default tenant
	var defaultTenantID string
	if defaultTenantSlug != "" {
		t, err := tenantStore.GetBySlug(defaultTenantSlug)
		if err != nil {
			t, err = tenantStore.Create(defaultTenantSlug, defaultTenantSlug)
			if err != nil {
				log.Fatalf("Failed to create default tenant: %v", err)
			}
			log.Printf("Default tenant created: %s (id: %s)", defaultTenantSlug, t.ID)
		}
		defaultTenantID = t.ID
	}

	// Enable registration on default tenant if requested (e.g. for E2E tests)
	if os.Getenv("DEFAULT_TENANT_REGISTRATION") != "" && defaultTenantID != "" {
		if err := tenantStore.UpdateRegistrationEnabled(defaultTenantID, true); err != nil {
			log.Printf("Warning: failed to enable registration on default tenant: %v", err)
		} else {
			log.Printf("Registration enabled on default tenant (DEFAULT_TENANT_REGISTRATION)")
		}
	}

	// Seed admin into default tenant scope
	scopedIAM := iamStore.ForTenant(defaultTenantID)
	if adminEmail != "" && adminPassword != "" {
		if err := scopedIAM.SeedAdmin(adminEmail, adminPassword, "Admin"); err != nil {
			log.Fatalf("Failed to seed admin: %v", err)
		}
		log.Printf("Admin account seeded: %s", adminEmail)
	}

	// Startup import from TENANT_CONFIG env var (accepts JSON array or single object)
	if tenantConfigPath := os.Getenv("TENANT_CONFIG"); tenantConfigPath != "" {
		data, err := os.ReadFile(tenantConfigPath)
		if err != nil {
			log.Fatalf("Failed to read TENANT_CONFIG file %s: %v", tenantConfigPath, err)
		}
		configs, err := parseTenantConfigs(data)
		if err != nil {
			log.Fatalf("Failed to parse TENANT_CONFIG: %v", err)
		}
		for _, cfg := range configs {
			result, err := tenant.ImportTenantConfig(tenantStore, iamStore, marketingStore, cfg)
			if err != nil {
				log.Fatalf("Failed to import tenant config %q: %v", cfg.Slug, err)
			}
			if result.Skipped {
				log.Printf("Tenant %q already exists (id: %s), skipped import", cfg.Slug, result.TenantID)
			} else {
				log.Printf("Tenant %q imported (id: %s)", cfg.Slug, result.TenantID)
			}
			// Count only: contact warnings name the contact, which must not
			// reach long-lived logs. The import response carries the details.
			if n := len(result.Warnings); n > 0 {
				log.Printf("Tenant %q import: %d warnings (dropped can_create_tenants flags, skipped contacts)", cfg.Slug, n)
			}
		}
	}

	// Only after the seed and the startup import: a boot needs no network.
	if breachCheck {
		iamStore.EnableBreachCheck()
		log.Println("Breached-password check enabled (PASSWORD_BREACH_CHECK)")
	}

	// SMTP configuration
	smtpHost := os.Getenv("SMTP_HOST")
	smtpPort := envOr("SMTP_PORT", "587")
	smtpUser := os.Getenv("SMTP_USER")
	smtpPassword := os.Getenv("SMTP_PASSWORD")
	smtpFrom := os.Getenv("SMTP_FROM")
	smtpFromName := envOr("SMTP_FROM_NAME", "launch-kit")
	smtpRateMS, _ := strconv.Atoi(envOr("SMTP_RATE_MS", "100"))

	// Eagerly load RSA key for default tenant so startup fails fast on key issues
	if _, err := scopedIAM.LoadOrCreateRSAKey(); err != nil {
		log.Fatalf("Failed to load/create RSA key: %v", err)
	}

	// Per-tenant token registry (lazily loads RSA keys per tenant).
	// SlugFor lets CheckAdmin / CheckAdminCrossTenant resolve the right
	// issuer on a cold cache (#218).
	registry := iam.NewTokenRegistry(iamStore, issuer)
	registry.SlugFor = tenantStore.GetTenantSlug

	// Initialize mailer
	mailerMode := os.Getenv("MAILER_MODE")
	var mailer marketing.Mailer
	var captureMailer *marketing.CaptureMailer
	if mailerMode == "capture" {
		captureMailer = &marketing.CaptureMailer{}
		mailer = captureMailer
		log.Println("Capture mailer enabled (MAILER_MODE=capture)")
	} else if smtpHost != "" {
		mailer = &marketing.SMTPMailer{
			Host:     smtpHost,
			Port:     smtpPort,
			User:     smtpUser,
			Password: smtpPassword,
			From:     smtpFrom,
			FromName: smtpFromName,
		}
		log.Printf("SMTP mailer configured: %s:%s", smtpHost, smtpPort)
	} else {
		mailer = &marketing.LogMailer{}
		log.Println("No SMTP_HOST configured, using log-only mailer")
	}

	auditLog, err := audit.NewLog(db)
	if err != nil {
		log.Fatalf("Failed to initialize audit log: %v", err)
	}

	// Addresses on the suppression list (bounces, complaints, admin entries)
	// get no mail from any path: campaigns, flows, double opt-in and IAM mail.
	suppressions, err := suppression.NewStore(db)
	if err != nil {
		log.Fatalf("Failed to initialize suppression list: %v", err)
	}
	suppressionGuard := &suppression.Guard{Store: suppressions, Audit: auditLog}

	// Start campaign sender worker (with per-tenant SMTP support)
	sender := marketing.NewCampaignSender(marketingStore, mailer, issuer, smtpRateMS)
	sender.SetTenantProvider(tenantStore)
	sender.SetSuppressor(suppressionGuard)

	// S3 attachment support
	s3Bucket := os.Getenv("S3_BUCKET")
	if s3Bucket != "" {
		s3Region := envOr("S3_REGION", "eu-central-1")
		s3Endpoint := os.Getenv("S3_ENDPOINT")
		s3Client, err := marketing.NewS3Client(s3Region, s3Endpoint)
		if err != nil {
			log.Fatalf("Failed to initialize S3 client: %v", err)
		}
		sender.SetS3(s3Client, s3Bucket)
		// Purge a tenant's attachment objects (prefix tenants/<id>/) on tenant
		// deletion — closes the GDPR Art. 17 gap / storage leak (#262).
		tenantStore.SetObjectPurger(marketing.NewTenantObjectPurger(s3Client, s3Bucket))
		log.Printf("S3 attachment support enabled: bucket=%s region=%s", s3Bucket, s3Region)
	}

	sender.Start()

	iamHandler := newIAMHandler(iamStore, registry, issuer, defaultTenantID, tenantStore, auditLog, mailer, suppressionGuard, sessionTTL)

	// Google login (OIDC broker). INERT unless GOOGLE_OAUTH_CLIENT_ID is set:
	// the Authorize form hides the button and the start/callback routes 404.
	googleClientID := os.Getenv("GOOGLE_OAUTH_CLIENT_ID")
	iamHandler.GoogleLoginEnabled = googleClientID != ""
	iamHandler.TwoFactorEnabled = twoFactor
	if twoFactor {
		log.Println("Two-factor sign-in enabled (TWO_FACTOR_ENABLED)")
	}
	federationHandler := newFederationHandler(googleClientID, os.Getenv("GOOGLE_OAUTH_CLIENT_SECRET"), issuer, iamStore, tenantStore, auditLog, sessionTTL)
	if federationHandler != nil {
		log.Println("Google login enabled (GOOGLE_OAUTH_CLIENT_ID set)")
	}
	marketingHandler := marketing.NewHandler(marketingStore, iamStore, registry)
	marketingHandler.PlatformTenantID = defaultTenantID
	marketingHandler.AuditLog = auditLog
	marketingHandler.LeadCap = marketing.NewLeadCaptureCap(leadCapHourly, time.Hour)
	marketingHandler.SetSender(sender)

	flowExecutor := marketing.NewFlowExecutor(marketingStore, mailer, issuer)
	flowExecutor.SetTenantProvider(tenantStore)
	flowExecutor.SetAuditLog(auditLog)
	flowExecutor.SetSuppressor(suppressionGuard)
	flowTrigger := marketing.NewFlowTriggerHandler(marketingStore)
	// Wire the trigger handler so move/add steps that drop a contact into a
	// segment cascade into segment_added flows. Without this, cascading
	// journeys are dead in production (only tests called SetTriggerHandler).
	flowExecutor.SetTriggerHandler(flowTrigger)
	flowExecutor.Start()
	marketingHandler.SetFlowExecutor(flowExecutor)
	go purgeExpiredLeadConfirmations(marketingStore, time.Hour)
	marketingHandler.SetFlowTrigger(flowTrigger)
	if captureMailer != nil {
		marketingHandler.SetCaptureMailer(captureMailer)
	}

	// Auth routes (IAM, tenant-scoped)
	authMux := http.NewServeMux()
	authMux.HandleFunc("/register", iamHandler.Register)
	authMux.HandleFunc("/login", iamHandler.Login)
	authMux.HandleFunc("/authorize", iamHandler.Authorize)
	authMux.HandleFunc("/logout", iamHandler.Logout)
	authMux.HandleFunc("/token", iamHandler.Token)
	authMux.HandleFunc("/userinfo", iamHandler.UserInfo)
	authMux.HandleFunc("/jwks", iamHandler.JWKS)
	authMux.HandleFunc("/.well-known/openid-configuration", iamHandler.Discovery)
	authMux.HandleFunc("/revoke", iamHandler.Revoke)
	authMux.HandleFunc("/clients", iamHandler.CreateClient)
	authMux.HandleFunc("/password", iamHandler.ChangePassword)
	authMux.HandleFunc("/admin/users", iamHandler.AdminListUsers)
	authMux.HandleFunc("/admin/users/", iamHandler.AdminUserByID)
	authMux.HandleFunc("/admin/clients", iamHandler.AdminListClients)
	authMux.HandleFunc("/admin/clients/", iamHandler.AdminClientByID)
	authMux.HandleFunc("/activate/", iamHandler.Activate)
	authMux.HandleFunc("/forgot-password", iamHandler.ForgotPassword)
	authMux.HandleFunc("/reset-password/", iamHandler.ResetPassword)
	authMux.HandleFunc("/verify-email/", iamHandler.VerifyEmail)
	authMux.HandleFunc("/two-factor", iamHandler.TwoFactor)
	authMux.HandleFunc("/api-keys", iamHandler.APIKeys)
	authMux.HandleFunc("/introspect", iamHandler.Introspect)
	brandingHandler := &tenant.BrandingHandler{Store: tenantStore, IAMStore: iamStore, Registry: registry, PlatformTenantID: defaultTenantID, AuditLog: auditLog}
	authMux.Handle("/admin/branding", brandingHandler)
	authMux.Handle("/admin/branding/", brandingHandler)
	authMux.HandleFunc("/theme.css", iam.ServeThemeCSS)
	authMux.HandleFunc("/logo", iam.ServeLogo)
	iam.SetBrandingProvider(tenantStore)
	if federationHandler != nil {
		// Tenant-scoped start: /t/{slug}/auth/google/start (the /auth prefix is
		// stripped by domainRouter). The callback is registered at the fixed
		// root path below, since Google redirect URIs are static.
		authMux.HandleFunc("/google/start", federationHandler.Start)
	}

	// Marketing routes (tenant-scoped)
	marketingMux := http.NewServeMux()
	marketingMux.HandleFunc("/admin/contacts/import", marketingHandler.AdminImportContacts)
	marketingMux.HandleFunc("/admin/contacts", marketingHandler.AdminContacts)
	marketingMux.HandleFunc("/admin/contacts/", marketingHandler.AdminContactByID)
	marketingMux.HandleFunc("/admin/segments", marketingHandler.AdminSegments)
	marketingMux.HandleFunc("/admin/segments/", marketingHandler.AdminSegmentByID)
	marketingMux.HandleFunc("/admin/campaigns", marketingHandler.AdminCampaigns)
	marketingMux.HandleFunc("/admin/campaigns/", marketingHandler.AdminCampaignByID)
	marketingMux.HandleFunc("/admin/attachments", marketingHandler.AdminAttachments)
	marketingMux.HandleFunc("/admin/attachments/", marketingHandler.AdminAttachmentByID)
	marketingMux.HandleFunc("/admin/mails", marketingHandler.AdminMails)
	marketingMux.HandleFunc("/admin/mails/", marketingHandler.AdminMailByID)
	marketingMux.HandleFunc("/admin/flows", marketingHandler.AdminFlows)
	marketingMux.HandleFunc("/admin/flows/", marketingHandler.AdminFlowByID)
	marketingMux.HandleFunc("/admin/notifications", marketingHandler.AdminNotifications)
	marketingMux.HandleFunc("/track/", marketingHandler.TrackOpen)
	marketingMux.HandleFunc("/px/", marketingHandler.TrackPixel)
	marketingMux.HandleFunc("/click/", marketingHandler.TrackClick)
	marketingMux.HandleFunc("/unsubscribe/", marketingHandler.Unsubscribe)
	marketingMux.HandleFunc("/confirm/", marketingHandler.ConfirmLead)
	marketingMux.HandleFunc("/events", marketingHandler.EventTrigger)
	marketingMux.HandleFunc("/public/lead-capture", marketingHandler.PublicLeadCapture)
	marketingMux.HandleFunc(publicConfirmPath, marketingHandler.PublicConfirmLead)

	// Debug endpoints (only registered when MAILER_MODE=capture)
	if captureMailer != nil {
		marketingMux.HandleFunc("/admin/debug/sent-mails", marketingHandler.DebugSentMails)
		marketingMux.HandleFunc("/admin/debug/flow-tick", marketingHandler.DebugFlowTick)
	}

	// Domain router: dispatches to authMux or marketingMux based on path prefix
	domainRouter := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/auth/") || p == "/auth" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/auth")
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			authMux.ServeHTTP(w, r2)
			return
		}
		if strings.HasPrefix(p, "/marketing/") || p == "/marketing" {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/marketing")
			if r2.URL.Path == "" {
				r2.URL.Path = "/"
			}
			marketingMux.ServeHTTP(w, r2)
			return
		}
		http.NotFound(w, r)
	})

	// Platform routes (no tenant middleware)
	exportImportHandler := tenant.NewExportImportHandler(tenantStore, iamStore, marketingStore, registry, defaultTenantID)
	exportImportHandler.AuditLog = auditLog
	platformMux := http.NewServeMux()
	platformMux.HandleFunc("/health", iamHandler.Health)
	platformMux.HandleFunc("/openapi.yaml", serveOpenAPI)
	platformMux.HandleFunc("/assets/auth.css", iam.ServeAuthCSS)
	platformMux.HandleFunc("/assets/auth.js", iam.ServeAuthJS)
	platformMux.HandleFunc("/assets/fonts/", iam.ServeFont)
	platformMux.HandleFunc("/admin/tenants", exportImportHandler.ListOrCreate)
	platformMux.HandleFunc("/admin/tenants/import", exportImportHandler.Import)
	platformMux.HandleFunc("/admin/tenants/import-batch", exportImportHandler.ImportBatch)
	platformMux.HandleFunc("/admin/tenants/", exportImportHandler.ExportOrDelete)
	suppressionAdmin := &suppression.AdminHandler{Store: suppressions, IAMStore: iamStore, Registry: registry, PlatformTenantID: defaultTenantID, AuditLog: auditLog}
	platformMux.Handle("/admin/suppressions", suppressionAdmin)
	platformMux.Handle("/admin/suppressions/", suppressionAdmin)
	// Public: Amazon SNS posts SES bounces and complaints here. Each message
	// must carry a valid SNS signature.
	platformMux.Handle("/ses-feedback", &suppression.FeedbackHandler{
		Store:     suppressions,
		Verifier:  &suppression.Verifier{},
		TopicARNs: suppression.ParseTopicARNs(os.Getenv("SES_SNS_TOPIC_ARN")),
	})

	tenantHandler := pathutil.LegacyRedirectMiddleware(tenant.Middleware(tenantStore)(domainRouter))
	llmsTxtHandler := llmsHandler(issuer)
	rootHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path

		// Fixed, non-tenant-prefixed Google callback. Google redirect URIs are
		// static, so the tenant rides in the signed state, not the URL path.
		if federationHandler != nil && p == "/auth/google/callback" {
			federationHandler.Callback(w, r)
			return
		}

		if p == "/llms.txt" {
			llmsTxtHandler.ServeHTTP(w, r)
			return
		}

		// Platform routes
		if strings.HasPrefix(p, "/platform/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(p, "/platform")
			platformMux.ServeHTTP(w, r2)
			return
		}

		// Tenant-scoped routes
		if strings.HasPrefix(p, "/t/") {
			tenantHandler.ServeHTTP(w, r)
			return
		}

		http.NotFound(w, r)
	})

	warnIfProxyMisconfigured(issuer, os.Getenv("TRUSTED_PROXIES"))
	rateLimiter := NewRateLimiter(rateLimits, 5*time.Minute)
	wireRateLimiter(rateLimiter, iamHandler, tenantStore)
	// The lead-capture per-IP share sees the same client IP as the limiter.
	marketingHandler.ClientIP = rateLimiter.clientIP

	// Wrap with rate limiter, CSRF, then CORS + security headers, and finally
	// panic recovery as the outermost layer so a handler panic still yields a
	// clean 500 carrying the security headers instead of a dropped connection.
	handler := RecoveryMiddleware(SecurityHeadersMiddleware(CORSMiddleware(corsOrigins)(csrfGuard()(
		rateLimiter.Middleware(rootHandler)))))

	// Graceful shutdown: stop accepting new connections on SIGINT/SIGTERM,
	// drain in-flight requests, then stop the background workers so in-flight
	// campaigns/flows finish instead of being killed mid-send.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := newServer(":"+port, handler)

	// ListenAndServe returns ErrServerClosed the moment Shutdown closes the
	// listener, while the drain (Shutdown + worker Stop) is still running in
	// this goroutine. main must wait on drained before returning, or the
	// process exits mid-drain and the graceful shutdown is a no-op.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		log.Println("shutdown signal received, draining...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("server shutdown error: %v", err)
		}
		flowExecutor.Stop()
		sender.Stop()
	}()

	log.Printf("launch-kit starting on :%s (issuer: %s)", port, issuer)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Server failed: %v", err)
	}
	<-drained
	log.Println("server stopped")
}

// subkey derives the key labelled label from the SIGNING_KEY root; the label
// separates the uses.
func subkey(label string, root []byte) []byte {
	mac := hmac.New(sha256.New, root)
	mac.Write([]byte(label))
	return mac.Sum(nil)
}

// newServer bounds how long a client may take to send a request and read the
// response, so slow clients cannot hold connections and buffers open. No
// handler streams; one that outgrows WriteTimeout should extend its own
// deadline with http.ResponseController.SetWriteDeadline.
func newServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// smtpConfigProvider looks up per-tenant SMTP. Implemented by tenant.Store.
// Kept as an interface so tests can swap in a fake without a database.
type smtpConfigProvider interface {
	GetSMTPConfig(tenantID string) (host, port, user, password, from, fromName string, rateMS int, err error)
}

// transactionalSMTPProvider extends smtpConfigProvider with the auth-pipeline
// override. tenant.Store satisfies both.
type transactionalSMTPProvider interface {
	smtpConfigProvider
	GetTransactionalFrom(tenantID string) (from, fromName string, err error)
}

// transactionalSMTPAdapter wraps a transactionalSMTPProvider so it can be
// passed to newTenantAwareMailer as an smtpConfigProvider — overriding only
// the From / FromName fields with the per-tenant transactional override.
// When the override is empty (or the lookup errors), the marketing From is
// kept. This lets the IAM mailer use a separate identity (noreply@) without
// touching the marketing pipeline (which keeps using smtp_from directly).
type transactionalSMTPAdapter struct {
	p transactionalSMTPProvider
}

func (a *transactionalSMTPAdapter) GetSMTPConfig(tenantID string) (host, port, user, password, from, fromName string, rateMS int, err error) {
	host, port, user, password, from, fromName, rateMS, err = a.p.GetSMTPConfig(tenantID)
	if err != nil {
		return
	}
	txFrom, txFromName, txErr := a.p.GetTransactionalFrom(tenantID)
	if txErr == nil && txFrom != "" {
		from = txFrom
		if txFromName != "" {
			fromName = txFromName
		}
	}
	return
}

// smtpMailerFactory builds a Mailer from SMTP settings. Injectable so tests
// can verify per-tenant routing without opening an SMTP connection.
type smtpMailerFactory func(host, port, user, password, from, fromName string) marketing.Mailer

// defaultSMTPMailerFactory returns a real marketing.SMTPMailer.
func defaultSMTPMailerFactory(host, port, user, password, from, fromName string) marketing.Mailer {
	return &marketing.SMTPMailer{Host: host, Port: port, User: user, Password: password, From: from, FromName: fromName}
}

// resolveTenantSMTP returns the per-tenant SMTPMailer config when the tenant
// has SMTP configured. Falls back (ok=false) on empty tenantID, nil provider,
// provider error, or empty host.
func resolveTenantSMTP(p smtpConfigProvider, tenantID string) (marketing.SMTPMailer, bool) {
	if p == nil || tenantID == "" {
		return marketing.SMTPMailer{}, false
	}
	host, port, user, pass, from, fromName, _, err := p.GetSMTPConfig(tenantID)
	if err != nil || host == "" {
		return marketing.SMTPMailer{}, false
	}
	return marketing.SMTPMailer{Host: host, Port: port, User: user, Password: pass, From: from, FromName: fromName}, true
}

// newTenantAwareMailer wraps the platform fallback mailer with per-tenant SMTP
// routing. When a tenant has its own SMTP set, the mail is sent via that
// tenant's mailer (built by factory); otherwise the platform fallback is used.
// factory may be nil — defaultSMTPMailerFactory is used in that case. The
// chosen mailer sits behind s (nil: no check); a suppressed recipient gets no
// mail and the call returns nil, as the skip is audited, not an error.
func newTenantAwareMailer(p smtpConfigProvider, fallback marketing.Mailer, factory smtpMailerFactory, s marketing.Suppressor) iam.SendMailFunc {
	if factory == nil {
		factory = defaultSMTPMailerFactory
	}
	return func(tenantID, to, subject, htmlBody string) error {
		m := fallback
		if cfg, ok := resolveTenantSMTP(p, tenantID); ok {
			m = factory(cfg.Host, cfg.Port, cfg.User, cfg.Password, cfg.From, cfg.FromName)
		}
		err := marketing.SendMailForTenant(marketing.WithSuppression(m, s), tenantID, to, subject, htmlBody, nil, nil)
		if errors.Is(err, marketing.ErrSuppressed) {
			return nil
		}
		return err
	}
}

// parseTenantConfigs accepts JSON that is either a single ImportConfig object
// or an array of ImportConfig objects. Returns a slice in both cases.
func parseTenantConfigs(data []byte) ([]tenant.ImportConfig, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, nil
	}
	if data[0] == '[' {
		var configs []tenant.ImportConfig
		if err := json.Unmarshal(data, &configs); err != nil {
			return nil, err
		}
		return configs, nil
	}
	var cfg tenant.ImportConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return []tenant.ImportConfig{cfg}, nil
}

// newIAMHandler builds the OIDC/IAM handler with the tenant registration
// policy, audit log, tenant-aware mailer behind the suppression check s, and
// SSO session lifetime.
func newIAMHandler(iamStore *iam.Store, registry *iam.TokenRegistry, issuer, platformTenantID string, tenantStore *tenant.Store, auditLog *audit.Log, mailer marketing.Mailer, s marketing.Suppressor, sessionTTL time.Duration) *iam.Handler {
	h := iam.NewHandler(iamStore, registry, issuer)
	h.PlatformTenantID = platformTenantID
	h.Registration = tenantStore
	h.AuditLog = auditLog
	h.Mailer = newTenantAwareMailer(&transactionalSMTPAdapter{p: tenantStore}, mailer, nil, s)
	h.SessionTTL = sessionTTL
	return h
}

// newFederationHandler builds Google login, or returns nil when no client id
// is configured. Registration gates new accounts per tenant (#351); a Google
// sign-in starts an SSO session of sessionTTL (#352).
func newFederationHandler(clientID, clientSecret, issuer string, iamStore *iam.Store, tenantStore *tenant.Store, auditLog *audit.Log, sessionTTL time.Duration) *iam.FederationHandler {
	if clientID == "" {
		return nil
	}
	return &iam.FederationHandler{
		Fed:   iam.NewGoogleFederation(clientID, clientSecret, issuer+"/auth/google/callback"),
		Store: iamStore,
		ResolveSlug: func(slug string) (string, error) {
			t, err := tenantStore.GetBySlug(slug)
			if err != nil {
				return "", err
			}
			return t.ID, nil
		},
		AuditLog:     auditLog,
		Registration: tenantStore,
		SessionTTL:   sessionTTL,
	}
}

// envSwitch reads an on/off env variable: "1" or "true" turn it on, unset,
// "0" or "false" leave it off. Any other value is an error, so main refuses to
// start rather than guess.
func envSwitch(name string) (bool, error) {
	switch v := strings.ToLower(os.Getenv(name)); v {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%q: expected 1, true, 0 or false", name, v)
	}
}

// checkTwoFactorConfig refuses TOTP without KEY_ENCRYPTION_KEY: the secrets
// are sealed with it and never stored in plaintext. Only DEV_MODE runs
// without that key.
func checkTwoFactorConfig(enabled bool, keyEncryptionKey string) error {
	if enabled && keyEncryptionKey == "" {
		return errors.New("TWO_FACTOR_ENABLED needs KEY_ENCRYPTION_KEY to seal the TOTP secrets")
	}
	return nil
}

// ssoSessionTTL reads SSO_SESSION_TTL, the absolute lifetime of the SSO
// session (#352). Unset gives 12h; anything but a positive Go duration is an
// error, so main refuses to start rather than run on a default.
func ssoSessionTTL() (time.Duration, error) {
	v := os.Getenv("SSO_SESSION_TTL")
	if v == "" {
		return iam.DefaultSessionTTL, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("SSO_SESSION_TTL=%q: expected a positive duration such as 12h", v)
	}
	return d, nil
}

// wireRateLimiter hooks the limiter into what the middleware cannot see: the
// tenant lookup for the account dimension, and the per-account /password
// budget that ChangePassword charges after verifying the token, and who calls
// /introspect.
func wireRateLimiter(rl *RateLimiter, iamHandler *iam.Handler, tenantStore *tenant.Store) {
	rl.TenantExists = tenantExistsFunc(tenantStore)
	rl.TenantID = func(slug string) string {
		if t, err := tenantStore.GetBySlug(slug); err == nil {
			return t.ID
		}
		return ""
	}
	iamHandler.PasswordAttemptAllowed = rl.PasswordAttemptAllowed
	iamHandler.IntrospectAllowed = rl.IntrospectAllowed
}

// tenantExistsFunc reports whether a tenant slug resolves, for the rate
// limiter's account dimension. Only a definite miss (sql.ErrNoRows) counts as
// absent: on a lookup error the account bucket is still charged, so a busy or
// locked DB never lets a password check through uncharged.
func tenantExistsFunc(store *tenant.Store) func(string) bool {
	return func(slug string) bool {
		_, err := store.GetBySlug(slug)
		return !errors.Is(err, sql.ErrNoRows)
	}
}

// authRateLimits returns the per-minute limits for the auth endpoints
// (configurable via env). The hosted login form (POST /authorize, also its
// TOTP code step), the password change (POST /password) and the TOTP
// enrollment form (POST /two-factor) check credentials like /login, so they
// use the /login rate (per account /login and /authorize share one bucket, see
// RateLimiter.accountPath; /password keeps its own). The password forms behind
// mail links share one more bucket at that rate. /revoke checks client
// secrets like /token, so it uses the /token rate (own bucket). /api-keys may
// ask for a TOTP code, so it uses the /login rate; /introspect is called for
// each request to an app's API, so each app has its own, higher one; a call
// whose secret is not checked yet uses the /token rate first. An invalid
// value is an error: main refuses to start rather than run on a default.
func authRateLimits() (map[string]float64, error) {
	limits := map[string]float64{}
	for _, l := range []struct {
		key      string
		fallback float64
		paths    []string
	}{
		{"RATE_LIMIT_LOGIN", 10, []string{"/login", "/authorize", "/password", "/two-factor", "/api-keys", mailLinkPath}},
		{"RATE_LIMIT_REGISTER", 5, []string{"/register"}},
		{"RATE_LIMIT_FORGOT_PASSWORD", 3, []string{"/forgot-password"}},
		{"RATE_LIMIT_TOKEN", 20, []string{"/token", ssoAuthorizePath, "/logout", "/revoke", clientAuthPath}},
		{"RATE_LIMIT_INTROSPECT", 6000, []string{introspectPath}},
		{"RATE_LIMIT_LEAD_CAPTURE", 5, []string{"/public/lead-capture"}},
		{"RATE_LIMIT_LEAD_CONFIRM", 10, []string{confirmPathPrefix}},
	} {
		rate, err := rateEnvOr(l.key, l.fallback)
		if err != nil {
			return nil, err
		}
		for _, p := range l.paths {
			limits[p] = rate
		}
	}
	return limits, nil
}

// purgeExpiredLeadConfirmations deletes expired double-opt-in rows every
// interval, so no data stays for people who never confirm (#465).
func purgeExpiredLeadConfirmations(store *marketing.Store, interval time.Duration) {
	for range time.Tick(interval) {
		if n, err := store.DeleteExpiredLeadConfirmations(time.Now().UTC()); err != nil {
			log.Printf("lead confirmations: purge expired: %v", err)
		} else if n > 0 {
			log.Printf("lead confirmations: purged %d expired", n)
		}
	}
}

// leadCaptureTenantHourly reads LEAD_CAPTURE_TENANT_HOURLY, the per-tenant cap
// on valid public lead-capture submissions per hour (#431). Unset gives 100;
// anything but a positive whole number is an error.
func leadCaptureTenantHourly() (int, error) {
	v := os.Getenv("LEAD_CAPTURE_TENANT_HOURLY")
	if v == "" {
		return 100, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("LEAD_CAPTURE_TENANT_HOURLY=%q: expected a positive whole number such as 100", v)
	}
	return n, nil
}

// rateEnvOr reads a requests-per-minute limit from env key. Unset gives
// fallback; anything but a plain positive finite number is an error.
func rateEnvOr(key string, fallback float64) (float64, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || !(f > 0) || math.IsInf(f, 1) {
		return 0, fmt.Errorf("%s=%q: expected a plain per-minute number such as 5", key, v)
	}
	return f, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// isMigrationExpectedError returns true for errors that indicate a column
// already exists, which is expected when migrations run on an existing database.
func isMigrationExpectedError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "duplicate column") ||
		strings.Contains(lower, "already has column")
}

// addAdminAPIGrant adds clients.can_use_admin_api once. Confidential clients
// that exist at that moment keep the admin API access their service tokens
// had before the grant existed; clients created later start without it.
func addAdminAPIGrant(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('clients') WHERE name = 'can_use_admin_api'").Scan(&n); err != nil || n > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("ALTER TABLE clients ADD COLUMN can_use_admin_api INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	res, err := tx.Exec("UPDATE clients SET can_use_admin_api = 1 WHERE public = 0")
	if err != nil {
		return err
	}
	if granted, _ := res.RowsAffected(); granted > 0 {
		log.Printf("migration: granted can_use_admin_api to %d existing confidential clients", granted)
	}
	return tx.Commit()
}

// execMigrations runs each ALTER statement, ignoring "column already exists"
// errors but returning any unexpected error immediately.
func execMigrations(db *sql.DB, stmts []string) error {
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			if isMigrationExpectedError(err.Error()) {
				log.Printf("migrate: skipped (already exists): %s", stmt)
				continue
			}
			return fmt.Errorf("migration failed: %s: %w", stmt, err)
		}
	}
	return nil
}

func openDB(dbPath string) (*sql.DB, error) {
	db, err := openSQLite(dbPath)
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return db, nil
}

// openSQLite opens the database with the connection pragmas, without
// migrating it.
func openSQLite(dbPath string) (*sql.DB, error) {
	// Foreign keys and busy_timeout MUST be set in the DSN, not via db.Exec:
	// db.Exec("PRAGMA foreign_keys=ON") only applies to a single pooled
	// connection, so ON DELETE CASCADE silently fails to fire on the other
	// connections the pool opens. modernc.org/sqlite applies _pragma options on
	// every new connection, so this enforces FKs and a 5s lock wait everywhere.
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	dsn := dbPath + sep + "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	// WAL is a persistent property of the database file, so setting it once on
	// any connection is sufficient (unlike the per-connection pragmas above).
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return nil, fmt.Errorf("pragma journal_mode=WAL: %w", err)
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	schema := `
	CREATE TABLE IF NOT EXISTS tenants (
		id TEXT PRIMARY KEY,
		slug TEXT UNIQUE NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS users (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		password_hash TEXT NOT NULL,
		name TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT 'user',
		created_at DATETIME NOT NULL,
		reset_token TEXT,
		reset_token_expires_at DATETIME,
		email_verified INTEGER NOT NULL DEFAULT 0,
		UNIQUE(tenant_id, email)
	);

	CREATE TABLE IF NOT EXISTS clients (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		secret_hash TEXT NOT NULL,
		name TEXT NOT NULL,
		redirect_uris TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		public INTEGER NOT NULL DEFAULT 0,
		can_create_tenants INTEGER NOT NULL DEFAULT 0,
		post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]',
		api_key_scopes TEXT NOT NULL DEFAULT '[]'
	);

	CREATE TABLE IF NOT EXISTS auth_codes (
		code TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		client_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		redirect_uri TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '',
		nonce TEXT NOT NULL DEFAULT '',
		code_challenge TEXT NOT NULL DEFAULT '',
		code_challenge_method TEXT NOT NULL DEFAULT '',
		expires_at DATETIME NOT NULL,
		used INTEGER NOT NULL DEFAULT 0,
		auth_time INTEGER NOT NULL DEFAULT 0,
		session_id TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS refresh_tokens (
		token TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		client_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		scope TEXT NOT NULL DEFAULT '',
		expires_at DATETIME NOT NULL,
		revoked INTEGER NOT NULL DEFAULT 0,
		auth_time INTEGER NOT NULL DEFAULT 0,
		-- id_hash of the SSO session it was issued under; logout revokes it (#353).
		session_id TEXT NOT NULL DEFAULT ''
	);

	-- SSO sessions (#352): id_hash is the SHA-256 of the lk_session cookie;
	-- the raw id is never stored. auth_time is Unix seconds.
	CREATE TABLE IF NOT EXISTS sessions (
		id_hash TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		user_id TEXT NOT NULL,
		auth_time INTEGER NOT NULL,
		expires_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(tenant_id, user_id);
	CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
	CREATE INDEX IF NOT EXISTS idx_auth_codes_expires ON auth_codes(expires_at);

	-- Pending hosted sign-ups: the mail link proves the email, then the user
	-- sets a password. token_hash is the SHA-256 of the mailed token.
	CREATE TABLE IF NOT EXISTS signup_tokens (
		token_hash TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		email TEXT NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL
	);
	DROP INDEX IF EXISTS idx_signup_tokens_email;
	CREATE INDEX IF NOT EXISTS idx_signup_tokens_email_lower ON signup_tokens(tenant_id, lower(email));

	-- Last "you already have an account" mail per address, so the sign-up
	-- form cannot flood an existing user's inbox. email is stored lowercase.
	CREATE TABLE IF NOT EXISTS signup_notices (
		tenant_id TEXT NOT NULL,
		email TEXT NOT NULL,
		sent_at DATETIME NOT NULL,
		PRIMARY KEY (tenant_id, email)
	);

	CREATE TABLE IF NOT EXISTS keys (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		private_key_pem TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		active INTEGER NOT NULL DEFAULT 1,
		expires_at DATETIME
	);

	CREATE TABLE IF NOT EXISTS contacts (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		user_id TEXT REFERENCES users(id),
		unsubscribed INTEGER NOT NULL DEFAULT 0,
		unsubscribe_token TEXT UNIQUE NOT NULL,
		invite_token TEXT UNIQUE,
		invite_token_expires_at DATETIME,
		consent_source TEXT NOT NULL,
		consent_at DATETIME NOT NULL,
		created_at DATETIME NOT NULL,
		attributes TEXT NOT NULL DEFAULT '{}',
		UNIQUE(tenant_id, email)
	);

	CREATE TABLE IF NOT EXISTS segments (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		confirm_mail_slug TEXT NOT NULL DEFAULT '',
		confirm_locale TEXT NOT NULL DEFAULT 'de',
		confirm_page_url TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, name)
	);

	CREATE TABLE IF NOT EXISTS contact_segments (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, segment_id)
	);

	CREATE TABLE IF NOT EXISTS campaigns (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		subject TEXT NOT NULL,
		html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '',
		from_email TEXT NOT NULL DEFAULT '',
		attachment_url TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		sent_at DATETIME,
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS campaign_segments (
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		segment_id TEXT NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (campaign_id, segment_id)
	);

	CREATE TABLE IF NOT EXISTS attachments (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		s3_key TEXT NOT NULL,
		filename TEXT NOT NULL,
		content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
		size_bytes INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		UNIQUE(tenant_id, s3_key)
	);

	CREATE TABLE IF NOT EXISTS campaign_recipients (
		id TEXT PRIMARY KEY,
		campaign_id TEXT NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id),
		status TEXT NOT NULL DEFAULT 'queued',
		error_message TEXT NOT NULL DEFAULT '',
		sent_at DATETIME,
		opened_at DATETIME,
		UNIQUE(campaign_id, contact_id)
	);

	CREATE TABLE IF NOT EXISTS mails (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		slug TEXT NOT NULL,
		subject TEXT NOT NULL,
		html_body TEXT NOT NULL,
		from_name TEXT NOT NULL DEFAULT '',
		from_email TEXT NOT NULL DEFAULT '',
		attachment_ids TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		UNIQUE(tenant_id, slug)
	);

	CREATE TABLE IF NOT EXISTS flows (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		trigger_event TEXT NOT NULL DEFAULT '',
		trigger_segment_id TEXT,
		yaml_definition TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'draft',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS flow_enrollments (
		id TEXT PRIMARY KEY,
		flow_id TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		current_step INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active',
		enrolled_at DATETIME NOT NULL,
		next_run_at DATETIME,
		completed_at DATETIME,
		journey_chain TEXT NOT NULL DEFAULT '',
		webhook_attempt INTEGER NOT NULL DEFAULT 0,
		step_attempt INTEGER NOT NULL DEFAULT 0,
		claimed_at DATETIME
	);

	CREATE TABLE IF NOT EXISTS flow_send_log (
		id TEXT PRIMARY KEY,
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		campaign_id TEXT,
		sent_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS flow_step_log (
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (enrollment_id, step_index)
	);

	CREATE TABLE IF NOT EXISTS flow_webhook_log (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		enrollment_id TEXT NOT NULL REFERENCES flow_enrollments(id) ON DELETE CASCADE,
		step_index INTEGER NOT NULL,
		url_host TEXT NOT NULL,
		status_code INTEGER NOT NULL DEFAULT 0,
		attempt INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_flow_webhook_log_enrollment ON flow_webhook_log(enrollment_id);

	CREATE TABLE IF NOT EXISTS contact_properties (
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		tenant_id TEXT NOT NULL DEFAULT '',
		key TEXT NOT NULL,
		value TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (contact_id, key)
	);

	CREATE TABLE IF NOT EXISTS tracking_events (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL,
		event_type TEXT NOT NULL,
		email_slug TEXT NOT NULL DEFAULT '',
		link_url TEXT NOT NULL DEFAULT '',
		timestamp DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		contact_id TEXT NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
		team TEXT NOT NULL,
		message TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS federated_identities (
		provider TEXT NOT NULL,
		provider_sub TEXT NOT NULL,
		user_id TEXT NOT NULL,
		tenant_id TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		UNIQUE(provider, provider_sub, tenant_id)
	);
	`
	_, err := db.Exec(schema)
	if err != nil {
		return err
	}

	// Add columns for existing databases (safe to call multiple times).
	// "duplicate column" errors are expected and ignored; real errors fail the migration.
	if err := execMigrations(db, append([]string{
		"ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'user'",
		"ALTER TABLE users ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE contacts ADD COLUMN invite_token TEXT UNIQUE",
		"ALTER TABLE contacts ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE contacts ADD COLUMN attributes TEXT NOT NULL DEFAULT '{}'",
		"ALTER TABLE clients ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE clients ADD COLUMN public INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE clients ADD COLUMN can_create_tenants INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE auth_codes ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE refresh_tokens ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE auth_codes ADD COLUMN auth_time INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE refresh_tokens ADD COLUMN auth_time INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE auth_codes ADD COLUMN session_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE refresh_tokens ADD COLUMN session_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE clients ADD COLUMN post_logout_redirect_uris TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE clients ADD COLUMN api_key_scopes TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE keys ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE segments ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE campaigns ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE contact_segments ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE campaign_segments ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN registration_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE tenants ADD COLUMN smtp_host TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_port TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_user TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_password TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_from TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_from_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_transactional_from TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_transactional_from_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE tenants ADD COLUMN smtp_rate_ms INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE campaigns ADD COLUMN attachment_url TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE campaigns ADD COLUMN attachment_ids TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE flow_send_log ADD COLUMN mail_id TEXT",
		"ALTER TABLE campaigns ADD COLUMN mail_id TEXT",
		"ALTER TABLE campaigns ADD COLUMN mail_snapshot TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE flow_enrollments ADD COLUMN journey_chain TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE flow_enrollments ADD COLUMN webhook_attempt INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE flow_enrollments ADD COLUMN step_attempt INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE flow_enrollments ADD COLUMN claimed_at DATETIME",
		"ALTER TABLE segments ADD COLUMN confirm_mail_slug TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE segments ADD COLUMN confirm_locale TEXT NOT NULL DEFAULT 'de'",
		"ALTER TABLE segments ADD COLUMN confirm_page_url TEXT NOT NULL DEFAULT ''",
	}, tenant.BrandingMigrations...)); err != nil {
		return err
	}
	if err := addAdminAPIGrant(db); err != nil {
		return err
	}

	// Pending double-opt-in confirmations (#465). After the ALTERs: its FK
	// names segments.
	if _, err := db.Exec(marketing.LeadConfirmationsSchema); err != nil {
		return err
	}

	// Backfill tenant_id on the segment join tables from their parent segment
	// for rows written before the tables were tenant-scoped (issue #260).
	if err := marketing.BackfillSegmentTenantIDs(db); err != nil {
		return err
	}

	// Harden contacts.user_id: ON DELETE SET NULL + same-tenant enforcement
	// (issue #269). Idempotent — rebuilds only when the FK is not already
	// SET NULL.
	if err := marketing.MigrateContactsUserIDFK(db); err != nil {
		return err
	}
	// Lead capture and double opt-in match addresses in any letter case.
	// After the rebuild above, which would drop the index.
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_contacts_email_lower ON contacts(tenant_id, lower(email))"); err != nil {
		return err
	}

	// Scope federated identity uniqueness to the tenant (issue #358).
	// Idempotent — rebuilds only while the old global constraint exists.
	if err := iam.MigrateFederatedIdentitiesTenantUnique(db); err != nil {
		return err
	}

	// Drop identity links of deleted users (issue #397). Runs after the
	// rebuild above. Idempotent — deletes only links without a user.
	if err := iam.DeleteOrphanedFederatedIdentities(db); err != nil {
		return err
	}

	// Track proven emails; Google links only into those (issue #430). Runs
	// after the two above, so dropped links verify nobody. Once only.
	if err := iam.MigrateUsersEmailVerified(db); err != nil {
		return err
	}

	if err := marketing.DedupFlowsBeforeUniqueIndex(db); err != nil {
		return err
	}
	if err := marketing.EnsureFlowsUniqueIndex(db); err != nil {
		return err
	}

	if err := marketing.BackfillMailsFromCampaigns(db); err != nil {
		return err
	}

	if err := marketing.BackfillCampaignMailLinks(db); err != nil {
		return err
	}

	if err := iam.EnsureTwoFactorSchema(db); err != nil {
		return err
	}

	if err := iam.EnsureClientCapabilitySchema(db); err != nil {
		return err
	}

	if err := iam.EnsureAPIKeySchema(db); err != nil {
		return err
	}

	return marketing.MigrateCampaignsDropLegacyColumns(db)
}
