package main

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/jenslaufer/launch-kit/audit"
	"github.com/jenslaufer/launch-kit/iam"
)

// runTwoFactorReset is the break-glass command for a user locked out of TOTP
// (#33):
//
//	docker compose exec launch-kit /app/launch-kit two-factor-reset --tenant <slug> --email <address>
//
// It opens the instance's database (DATABASE_PATH), removes the user's
// secret and recovery codes, and writes the audit entry two_factor_reset with
// actor "break-glass". It prints one success line; errors go to stderr.
// Exit codes: 0 done, 1 failed or nothing to reset, 2 usage.
func runTwoFactorReset(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("two-factor-reset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	slug := fs.String("tenant", "", "tenant slug")
	email := fs.String("email", "", "email address of the user")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *slug == "" || *email == "" || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: launch-kit two-factor-reset --tenant <slug> --email <address>")
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "two-factor-reset: "+format+"\n", a...)
		return 1
	}

	// No migrate: the server that owns the database already did.
	db, err := openSQLite(envOr("DATABASE_PATH", "launch-kit.db"))
	if err != nil {
		return fail("%v", err)
	}
	defer db.Close()

	// The id only: loading the tenant would decrypt its SMTP password.
	var tenantID string
	err = db.QueryRow("SELECT id FROM tenants WHERE slug = ?", *slug).Scan(&tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return fail("no tenant %q", *slug)
	}
	if err != nil {
		return fail("%v", err)
	}
	store := iam.NewStore(db).ForTenant(tenantID)
	user, err := store.GetUserByEmail(*email)
	if err != nil {
		return fail("no user %q in tenant %q", *email, *slug)
	}
	removed, err := store.RemoveTwoFactor(user.ID)
	if err != nil {
		return fail("%v", err)
	}
	if !removed {
		return fail("%s has no two-factor sign-in; nothing to reset", *email)
	}

	auditLog, err := audit.NewLog(db)
	if err == nil {
		err = auditLog.Record(audit.Entry{
			TenantID: tenantID,
			Actor:    "break-glass",
			Action:   audit.ActionTwoFactorReset,
			Target:   user.Email,
			TargetID: user.ID,
			Result:   audit.ResultSuccess,
		})
	}
	if err != nil {
		return fail("two-factor removed, but the audit entry failed: %v", err)
	}
	fmt.Fprintf(stdout, "two-factor sign-in removed for %s in tenant %s\n", user.Email, *slug)
	return 0
}
