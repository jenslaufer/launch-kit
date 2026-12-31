package iam

import "log"

// texts is the string table of one language for the hosted auth pages and
// auth mails. Templates read it through the "t" function, handlers through
// authCtx.t.
type texts map[string]string

// get returns the text of key; an unknown key shows as itself, so a typo is
// visible instead of an empty heading.
func (t texts) get(key string) string {
	if key == "" {
		return ""
	}
	if s, ok := t[key]; ok {
		return s
	}
	log.Printf("[iam.locale] missing text %q", key)
	return key
}

// textsFor returns the table of lang: English for "en", else German.
func textsFor(lang string) texts {
	if lang == "en" {
		return authTexts["en"]
	}
	return authTexts["de"]
}

// pageLang maps a language to the template set: "en" or "de".
func pageLang(lang string) string {
	if lang == "en" {
		return "en"
	}
	return "de"
}

// authTexts holds every user-facing string of the hosted auth flows. Both
// languages carry the same keys (a test checks).
var authTexts = map[string]texts{
	"de": {
		// layout
		"imprint": "Impressum", "privacy": "Datenschutz", "terms": "Nutzungsbedingungen",
		"show_password": "Passwort anzeigen", "show_confirm": "Passwortbestätigung anzeigen",
		// shared form parts
		"email": "E-Mail", "name": "Name", "password": "Passwort", "confirm_password": "Passwort bestätigen",
		"continue_to": "weiter zu", "retry": "Erneut versuchen", "back_to_login": "Zurück zur Anmeldung",
		"try_again_moment": "Bitte versuche es in einem Moment erneut.",
		// login
		"sign_in": "Anmelden", "or": "oder", "google": "Mit Google anmelden", "forgot_link": "Passwort vergessen?",
		"no_account": "Noch kein Konto?", "create_account": "Konto erstellen",
		"login.expired": "Die Anmeldung ist abgelaufen. Bitte versuche es erneut.",
		"login.wrong":   "E-Mail oder Passwort ist falsch.",
		"login.blocked": "Anmeldung nicht möglich", "login.failed": "Anmeldung fehlgeschlagen",
		"login.bad_link":  "Dieser Anmeldelink ist ungültig. Bitte starte die Anmeldung in der App neu.",
		"login.too_large": "Die Anfrage ist zu groß. Bitte starte die Anmeldung in der App neu.",
		// password rules
		"pw.mismatch": "Passwörter stimmen nicht überein",
		"pw.short":    "Passwort zu kurz", "pw.short_body": "Das Passwort muss mindestens %d Zeichen lang sein.",
		"pw.long": "Passwort zu lang", "pw.long_body": "Das Passwort darf höchstens 72 Byte lang sein.",
		"pw.breached": "Passwort ist nicht sicher", "pw.breached_body": "Dieses Passwort steht in einem bekannten Datenleck. Angreifer probieren solche Passwörter zuerst. Bitte wähle ein anderes.",
		// activate
		"activate.title": "Konto aktivieren", "activate.submit": "Aktivieren",
		"activate.invalid": "Ungültiger oder abgelaufener Einladungslink.",
		"activate.done":    "Konto aktiviert", "activate.done_body": "Dein Konto wurde erstellt. Du kannst dich jetzt anmelden.",
		// forgot and reset
		"forgot.title": "Passwort vergessen", "send_link": "Link senden",
		"forgot.intro": "Gib deine E-Mail-Adresse ein. Wir senden dir einen Link, mit dem du ein neues Passwort setzt.",
		"forgot.sent":  "E-Mail unterwegs", "check_inbox": "Postfach prüfen",
		"forgot.sent_body": "Falls ein Konto existiert, ist eine E-Mail unterwegs.",
		"reset.title":      "Passwort zurücksetzen", "reset.new_password": "Neues Passwort",
		"reset.invalid": "Ungültiger oder abgelaufener Link zum Zurücksetzen.",
		"reset.done":    "Passwort zurückgesetzt", "reset.done_body": "Dein Passwort wurde zurückgesetzt. Du kannst dich jetzt anmelden.",
		// sign-up
		"continue": "Weiter", "have_account": "Schon ein Konto?",
		"signup.hint":    "Wir schicken dir einen Link. Damit bestätigst du deine Adresse und legst dein Passwort fest.",
		"signup.blocked": "Registrierung nicht möglich", "signup.failed": "Registrierung fehlgeschlagen",
		"signup.closed":    "Für diese App ist keine Registrierung möglich.",
		"signup.sent_body": "Wir haben dir eine E-Mail geschickt. Bestätige darin deine Adresse, dann legst du dein Passwort fest.",
		"signup.bad_email": "Bitte gib eine gültige E-Mail-Adresse ein.",
		"signup.bad_name":  "Bitte gib deinen Namen ein (höchstens 200 Zeichen).",
		"verify.title":     "Passwort festlegen",
		"verify.invalid":   "Ungültiger oder abgelaufener Bestätigungslink.", "verify.invalid_body": "Starte die Registrierung bitte erneut.",
		"verify.too_large": "Die Anfrage ist zu groß. Bitte öffne den Link aus der E-Mail erneut.",
		"verify.expired":   "Sitzung abgelaufen", "verify.reopen": "Bitte öffne den Link aus der E-Mail erneut.",
		"verify.exists": "Konto existiert bereits", "verify.exists_body": "Für diese E-Mail-Adresse gibt es schon ein Konto. Melde dich damit an.",
		"verify.done": "Konto erstellt", "verify.done_body": "Dein Konto ist bereit. Du kannst dich jetzt anmelden.",
		"verify.done_login": "Dein Konto ist bereit. Bitte melde dich an.",
		// logout
		"sign_out": "Abmelden", "logout.question": "Abmelden?",
		"logout.signed_in_as": "Du bist als", "logout.signed_in_end": " angemeldet.",
		"logout.all":     "Du wirst von allen Apps abgemeldet.",
		"logout.blocked": "Abmelden nicht möglich", "logout.bad_request": "Die Anfrage ist ungültig.",
		"logout.bad_link": "Dieser Abmeldelink ist ungültig. Bitte melde dich in der App ab.",
		"logout.done":     "Abgemeldet", "logout.done_body": "Du bist jetzt von allen Apps abgemeldet.",
		"logout.expired": "Die Abmeldung ist abgelaufen. Bitte versuche es erneut.",
		"logout.failed":  "Abmelden fehlgeschlagen", "try_again_later": "Bitte versuche es später erneut.",
		"rate.heading": "Bitte kurz warten", "rate.body": "Zu viele Versuche. Bitte in einer Minute erneut versuchen.",
		// two-factor sign-in (#33)
		"2fa.title":             "Zwei-Faktor-Anmeldung",
		"2fa.code":              "Code",
		"2fa.code_hint":         "Der 6-stellige Code aus deiner Authenticator-App oder ein Wiederherstellungscode.",
		"2fa.verify":            "Bestätigen",
		"2fa.wrong":             "Der Code ist falsch oder schon benutzt.",
		"2fa.restart":           "Zu viele falsche Codes. Bitte melde dich erneut an.",
		"2fa.expired":           "Die Anmeldung ist abgelaufen. Bitte melde dich erneut an.",
		"2fa.blocked":           "Zu viele falsche Codes. Bitte versuche es in 15 Minuten erneut.",
		"2fa.setup_intro":       "Scanne den QR-Code mit deiner Authenticator-App oder gib den Schlüssel von Hand ein. Bestätige dann mit dem ersten Code.",
		"2fa.secret":            "Schlüssel:",
		"2fa.enable":            "Einschalten",
		"2fa.active_intro":      "Die Zwei-Faktor-Anmeldung ist eingeschaltet. Zum Ausschalten gib einen aktuellen Code oder einen Wiederherstellungscode ein.",
		"2fa.disable":           "Ausschalten",
		"2fa.codes_heading":     "Zwei-Faktor-Anmeldung ist eingeschaltet",
		"2fa.codes_intro":       "Bewahre diese Wiederherstellungscodes sicher auf. Jeder Code gilt einmal, falls du dein Gerät verlierst. Sie werden nur jetzt angezeigt.",
		"2fa.codes_label":       "Wiederherstellungscodes",
		"2fa.off":               "Zwei-Faktor-Anmeldung ausgeschaltet",
		"2fa.off_body":          "Du meldest dich wieder nur mit deinem Passwort an.",
		"2fa.need_session":      "Bitte zuerst anmelden",
		"2fa.need_session_body": "Melde dich in deiner App an und öffne diese Seite dann erneut.",
		"2fa.link":              "Zwei-Faktor-Anmeldung verwalten",

		"keys.title":           "API-Schlüssel",
		"keys.intro":           "Mit einem API-Schlüssel greift ein Skript oder Agent in deinem Namen auf %s zu. Behandle ihn wie ein Passwort.",
		"keys.not_offered":     "Diese App bietet keine API-Schlüssel an.",
		"keys.new_heading":     "Dein neuer API-Schlüssel",
		"keys.new_body":        "Kopiere ihn jetzt. Er wird nur dieses eine Mal angezeigt.",
		"keys.back":            "Zurück zu deinen Schlüsseln",
		"keys.created":         "Erstellt am",
		"keys.expires":         "gültig bis",
		"keys.expired":         "abgelaufen am",
		"keys.last_used":       "Zuletzt benutzt am",
		"keys.never_used":      "Noch nie benutzt",
		"keys.no_scopes":       "Ohne Rechte: Die App bietet sie nicht mehr an.",
		"keys.revoke":          "Widerrufen",
		"keys.revoke_warning":  "Alles, was diesen Schlüssel benutzt, verliert sofort den Zugriff. Das lässt sich nicht rückgängig machen.",
		"keys.revoke_confirm":  "Endgültig widerrufen",
		"keys.revoked":         "Der Schlüssel ist widerrufen.",
		"keys.already_created": "Dieser Schlüssel ist schon erstellt. Hast du ihn nicht kopiert, widerrufe ihn und erstelle einen neuen.",
		"keys.create_heading":  "Neuer Schlüssel",
		"keys.name":            "Name",
		"keys.name_hint":       "Woran du ihn wiedererkennst, zum Beispiel das Skript, das ihn benutzt.",
		"keys.scopes":          "Rechte",
		"keys.valid_for":       "Gültig für",
		"keys.days":            "Tage",
		"keys.create":          "Schlüssel erstellen",
		"keys.password_note":   "Wenn du dein Passwort änderst, bleiben deine Schlüssel gültig. Ein Schlüssel endet, wenn du ihn widerrufst oder er abläuft.",
		"keys.err_form":        "Das Formular ist ungültig. Bitte versuche es erneut.",
		"keys.err_name":        "Gib einen Namen mit höchstens 100 Zeichen ein.",
		"keys.err_scope":       "Wähle mindestens ein Recht aus der Liste.",
		"keys.err_days":        "Wähle, wie lange der Schlüssel gültig ist.",
		"keys.err_limit":       "Du hast schon 20 aktive Schlüssel für diese App. Widerrufe zuerst einen.",
		// branding preview sample data
		"preview.client": "Beispiel-App", "preview.email": "jana@beispiel.de",
		// mails: the body is a format string with the link as its only verb
		"mail.verify.subject": "Bestätige deine E-Mail-Adresse",
		"mail.verify.body": `<!DOCTYPE html><html><body>
<p>Bestätige deine E-Mail-Adresse und lege dein Passwort fest:</p>
<p><a href="%s">Konto erstellen</a></p>
<p>Der Link ist 24 Stunden gültig. Wenn du dich nicht registriert hast, ignoriere diese E-Mail.</p>
</body></html>`,
		"mail.known.subject": "Du hast bereits ein Konto",
		"mail.known.body": `<!DOCTYPE html><html><body>
<p>Für diese E-Mail-Adresse gibt es bereits ein Konto. Falls du dein Passwort nicht mehr weißt, setze es hier zurück:</p>
<p><a href="%s">Passwort zurücksetzen</a></p>
<p>Wenn du das nicht warst, ignoriere diese E-Mail.</p>
</body></html>`,
		"mail.reset.subject": "Passwort zurücksetzen",
		"mail.reset.body": `<!DOCTYPE html><html><body>
<p>Klicke auf den Link, um dein Passwort zurückzusetzen:</p>
<p><a href="%s">Passwort zurücksetzen</a></p>
<p>Der Link ist 1 Stunde gültig.</p>
</body></html>`,
		"mail.key.subject": "Neuer API-Schlüssel erstellt",
		"mail.key.body": `<!DOCTYPE html><html><body>
<p>In deinem Konto wurde ein API-Schlüssel für %s erstellt.</p>
<p>Name: %s<br>Rechte: %s<br>Gültig für: %d Tage</p>
<p>Warst du das nicht? Melde dich in der App an, widerrufe den Schlüssel über den Link und ändere dein Passwort. Ein neues Passwort allein beendet ihn nicht.</p>
<p><a href="%s">API-Schlüssel verwalten</a></p>
</body></html>`,
	},
	"en": {
		"imprint": "Imprint", "privacy": "Privacy", "terms": "Terms",
		"show_password": "Show password", "show_confirm": "Show password confirmation",
		"email": "Email", "name": "Name", "password": "Password", "confirm_password": "Confirm password",
		"continue_to": "continue to", "retry": "Try again", "back_to_login": "Back to sign-in",
		"try_again_moment": "Please try again in a moment.",
		"sign_in":          "Sign in", "or": "or", "google": "Sign in with Google", "forgot_link": "Forgot password?",
		"no_account": "No account yet?", "create_account": "Create account",
		"login.expired": "Your sign-in has expired. Please try again.",
		"login.wrong":   "Email or password is incorrect.",
		"login.blocked": "Sign-in not possible", "login.failed": "Sign-in failed",
		"login.bad_link":  "This sign-in link is invalid. Please start the sign-in again in the app.",
		"login.too_large": "The request is too large. Please start the sign-in again in the app.",
		"pw.mismatch":     "Passwords do not match",
		"pw.short":        "Password too short", "pw.short_body": "The password must be at least %d characters long.",
		"pw.long": "Password too long", "pw.long_body": "The password must not exceed 72 bytes.",
		"pw.breached": "Password is not safe", "pw.breached_body": "This password appears in a known data breach. Attackers try such passwords first. Please choose another one.",
		"activate.title": "Activate account", "activate.submit": "Activate",
		"activate.invalid": "Invalid or expired invitation link.",
		"activate.done":    "Account activated", "activate.done_body": "Your account has been created. You can sign in now.",
		"forgot.title": "Forgot password", "send_link": "Send link",
		"forgot.intro": "Enter your email address. We will send you a link to set a new password.",
		"forgot.sent":  "Email on its way", "check_inbox": "Check your inbox",
		"forgot.sent_body": "If an account exists, an email is on its way.",
		"reset.title":      "Reset password", "reset.new_password": "New password",
		"reset.invalid": "Invalid or expired reset link.",
		"reset.done":    "Password reset", "reset.done_body": "Your password has been reset. You can sign in now.",
		"continue": "Continue", "have_account": "Already have an account?",
		"signup.hint":    "We will send you a link to confirm your address and set your password.",
		"signup.blocked": "Sign-up not possible", "signup.failed": "Sign-up failed",
		"signup.closed":    "This app does not accept sign-ups.",
		"signup.sent_body": "We have sent you an email. Confirm your address there, then set your password.",
		"signup.bad_email": "Please enter a valid email address.",
		"signup.bad_name":  "Please enter your name (at most 200 characters).",
		"verify.title":     "Set password",
		"verify.invalid":   "Invalid or expired confirmation link.", "verify.invalid_body": "Please start the sign-up again.",
		"verify.too_large": "The request is too large. Please open the link from the email again.",
		"verify.expired":   "Session expired", "verify.reopen": "Please open the link from the email again.",
		"verify.exists": "Account already exists", "verify.exists_body": "An account already exists for this email address. Sign in with it.",
		"verify.done": "Account created", "verify.done_body": "Your account is ready. You can sign in now.",
		"verify.done_login": "Your account is ready. Please sign in.",
		"sign_out":          "Sign out", "logout.question": "Sign out?",
		"logout.signed_in_as": "You are signed in as", "logout.signed_in_end": ".",
		"logout.all":     "You will be signed out of all apps.",
		"logout.blocked": "Sign-out not possible", "logout.bad_request": "The request is invalid.",
		"logout.bad_link": "This sign-out link is invalid. Please sign out in the app.",
		"logout.done":     "Signed out", "logout.done_body": "You are now signed out of all apps.",
		"logout.expired": "Your sign-out has expired. Please try again.",
		"logout.failed":  "Sign-out failed", "try_again_later": "Please try again later.",
		"rate.heading": "Please wait a moment", "rate.body": "Too many attempts. Please try again in a minute.",
		"2fa.title":             "Two-factor authentication",
		"2fa.code":              "Code",
		"2fa.code_hint":         "The 6-digit code from your authenticator app, or a recovery code.",
		"2fa.verify":            "Verify",
		"2fa.wrong":             "The code is wrong or already used.",
		"2fa.restart":           "Too many wrong codes. Please sign in again.",
		"2fa.expired":           "Your sign-in has expired. Please sign in again.",
		"2fa.blocked":           "Too many wrong codes. Please try again in 15 minutes.",
		"2fa.setup_intro":       "Scan the QR code with your authenticator app or enter the key by hand. Then confirm with the first code.",
		"2fa.secret":            "Key:",
		"2fa.enable":            "Turn on",
		"2fa.active_intro":      "Two-factor authentication is on. To turn it off, enter a current code or a recovery code.",
		"2fa.disable":           "Turn off",
		"2fa.codes_heading":     "Two-factor authentication is on",
		"2fa.codes_intro":       "Keep these recovery codes safe. Each works once if you lose your device. They are shown only now.",
		"2fa.codes_label":       "Recovery codes",
		"2fa.off":               "Two-factor authentication turned off",
		"2fa.off_body":          "You sign in with your password only again.",
		"2fa.need_session":      "Please sign in first",
		"2fa.need_session_body": "Sign in to your app, then open this page again.",
		"2fa.link":              "Manage two-factor authentication",

		"keys.title":           "API keys",
		"keys.intro":           "With an API key, a script or agent uses %s on your behalf. Treat it like a password.",
		"keys.not_offered":     "This app does not offer API keys.",
		"keys.new_heading":     "Your new API key",
		"keys.new_body":        "Copy it now. It is shown only this once.",
		"keys.back":            "Back to your keys",
		"keys.created":         "Created",
		"keys.expires":         "expires",
		"keys.expired":         "expired",
		"keys.last_used":       "Last used",
		"keys.never_used":      "Never used",
		"keys.no_scopes":       "No permissions: the app no longer offers them.",
		"keys.revoke":          "Revoke",
		"keys.revoke_warning":  "Everything that uses this key loses access at once. This cannot be undone.",
		"keys.revoke_confirm":  "Revoke for good",
		"keys.revoked":         "The key is revoked.",
		"keys.already_created": "This key is already created. If you did not copy it, revoke it and create a new one.",
		"keys.create_heading":  "New key",
		"keys.name":            "Name",
		"keys.name_hint":       "How you will recognize it, for example the script that uses it.",
		"keys.scopes":          "Permissions",
		"keys.valid_for":       "Valid for",
		"keys.days":            "days",
		"keys.create":          "Create key",
		"keys.password_note":   "Your keys stay valid when you change your password. A key ends when you revoke it or when it expires.",
		"keys.err_form":        "The form is invalid. Please try again.",
		"keys.err_name":        "Enter a name of at most 100 characters.",
		"keys.err_scope":       "Choose at least one permission from the list.",
		"keys.err_days":        "Choose how long the key is valid.",
		"keys.err_limit":       "You already have 20 active keys for this app. Revoke one first.",
		"preview.client":       "Example App", "preview.email": "jane@example.com",
		"mail.verify.subject": "Confirm your email address",
		"mail.verify.body": `<!DOCTYPE html><html><body>
<p>Confirm your email address and set your password:</p>
<p><a href="%s">Create account</a></p>
<p>The link is valid for 24 hours. If you did not sign up, ignore this email.</p>
</body></html>`,
		"mail.known.subject": "You already have an account",
		"mail.known.body": `<!DOCTYPE html><html><body>
<p>An account already exists for this email address. If you forgot your password, reset it here:</p>
<p><a href="%s">Reset password</a></p>
<p>If this was not you, ignore this email.</p>
</body></html>`,
		"mail.reset.subject": "Reset your password",
		"mail.reset.body": `<!DOCTYPE html><html><body>
<p>Click the link below to reset your password:</p>
<p><a href="%s">Reset password</a></p>
<p>This link expires in 1 hour.</p>
</body></html>`,
		"mail.key.subject": "New API key created",
		"mail.key.body": `<!DOCTYPE html><html><body>
<p>An API key for %s was created in your account.</p>
<p>Name: %s<br>Permissions: %s<br>Valid for: %d days</p>
<p>Was this not you? Sign in to the app, revoke the key through the link and change your password. A new password alone does not end it.</p>
<p><a href="%s">Manage API keys</a></p>
</body></html>`,
	},
}
