---
name: launch-kit-leads
description: Capture leads on a landing page with double opt-in, and manage contacts and segment members. Use when asked to "add a signup form", "collect leads", "set up double opt-in", "create a waitlist", "import contacts", or "add a contact to a segment".
---

# Leads

All commands run from the repo root with `.env.agent` set up (see `.env.agent.example`). Installed as a plugin or extension instead of a clone, the tool sits two folders above this skill's folder: use `<skill folder>/../../tools/launch-kit-admin.mjs` in place of `tools/launch-kit-admin.mjs`. Keep the env file outside any project so no commit picks it up: `mkdir -p ~/.config/launch-kit; test -e ~/.config/launch-kit/.env.agent || cp <skill folder>/../../.env.agent.example ~/.config/launch-kit/.env.agent; chmod 600 ~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set). The tool finds it there when the working directory has no `.env.agent`; `.env.agent` below means that file, and never create one in the user's project. `<slug>` is the tenant slug. The form posts to a public endpoint; the person joins the segment only after clicking the link in a confirmation mail (GDPR, UWG §7).

## 1. Prepare

Ask the human for the tenant slug, a segment name, the page language (`de` or `en`) and an address they control for the test. The tenant needs a working sender: its SMTP settings (`launch-kit-tenant`), or the server's `SMTP_HOST`. Tenant SMTP wins over the server mailer. Without either, the server only logs recipient and subject; local tests use `MAILER_MODE=capture` (`launch-kit-setup`).

## 2. Confirmation mail

```sh
node tools/launch-kit-admin.mjs createMail --param slug=<slug> --json '{
  "slug": "confirm-de", "subject": "Bitte bestätige deine Anmeldung",
  "html_body": "<p>Hallo {{.Name}},</p><p><a href=\"{{.ConfirmURL}}\">Anmeldung bestätigen</a></p>"
}'
```

`html_body` must contain `{{.ConfirmURL}}`, else the segment in step 3 answers 400. The slug matches `^[a-z0-9]+(-[a-z0-9]+)*$`; a taken slug answers 409. Also available: `{{.Name}}`, `{{.Email}}`, `{{.Attr.<key>}}`. Check: `listMails --param slug=<slug>` shows the mail.

## 3. Segment with double opt-in

```sh
node tools/launch-kit-admin.mjs createSegment --param slug=<slug> --json '{
  "name": "waitlist-de", "description": "Landing page waitlist",
  "confirm_mail_slug": "confirm-de", "confirm_locale": "de"
}'
```

`confirm_locale` sets the language of the hosted confirm page (default `de`). Without `confirm_mail_slug` the segment is single opt-in: every submission joins at once. Check: `getSegment --param slug=<slug> --param id=<segment id>` shows `confirm_mail_slug`.

Optional, own confirm page (to deliver a lead magnet right there): `updateSegment --param slug=<slug> --param id=<segment id> --json '{"confirm_page_url": "https://<site>/confirm"}'`. The mail then links to `<url>#t=<token>`; the page posts the token to `/t/<slug>/marketing/public/confirm`. Copy the page from docs/integration.md, "Confirming on your own page". `https` only, no fragment. `"confirm_page_url": ""` returns to the hosted page.

## 4. Form snippet

CORS allows every origin (`*`); no allow-list to configure. Replace `<LAUNCH_KIT_URL>`, `<slug>` and the segment name:

```html
<form id="lead">
  <input type="email" name="email" required>
  <input type="text" name="name">
  <input type="text" name="hp" hidden tabindex="-1" autocomplete="off">
  <button>Subscribe</button>
</form>
<p id="lead-done" hidden>Almost done: check your inbox and confirm your address.</p>
<script>
document.getElementById('lead').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = new FormData(e.target);
  const r = await fetch('<LAUNCH_KIT_URL>/t/<slug>/marketing/public/lead-capture', {
    method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({email: f.get('email'), name: f.get('name'), hp: f.get('hp'), segment: 'waitlist-de'}),
  });
  if (!r.ok) return alert(r.status === 429 ? 'Please try again later.' : 'Please check your input.');
  e.target.hidden = true;
  document.getElementById('lead-done').hidden = false;
});
</script>
```

Rules:
- Keep the hidden `hp` field empty: a filled one is dropped silently.
- Every valid submission answers `200 {"status":"ok"}`, also for an unknown segment. So the text says "check your inbox", never "you are subscribed".
- Optional `attributes`: flat object, string values only (`"72"`, not `72`), at most 20 keys matching `^[a-z0-9_]{1,40}$`, values up to 500 characters. Use them in mails as `{{.Attr.<key>}}`.
- Names and attribute values that look like links or domains answer 400 (`Dr. Müller` passes, `Dr.Müller` fails).

## 5. Limits

- `RATE_LIMIT_LEAD_CAPTURE`: 5 requests per minute and IP (default).
- `LEAD_CAPTURE_TENANT_HOURLY`: 100 submissions per tenant and hour (default); one IP gets a tenth. Over it: 429, nothing stored or mailed.
- `RATE_LIMIT_LEAD_CONFIRM`: 10 confirm requests per minute and IP.
- One confirmation mail per address per 10 minutes, also when the send failed; the link works 7 days. Retest with a second address.

These are server env vars (deploy/.env.example). Changing them changes the host: **ask the human first**. Behind a proxy `TRUSTED_PROXIES` must be set, else all visitors share one IP budget.

## 6. Test

Submit the human's address (never an invented one):

```sh
curl -s -X POST <LAUNCH_KIT_URL>/t/<slug>/marketing/public/lead-capture \
  -H 'Content-Type: application/json' \
  -d '{"email": "<human address>", "name": "Test", "segment": "waitlist-de", "hp": ""}'
```

Expect `{"status":"ok"}`. With SMTP the human gets the mail, clicks the link and presses the button. In local test mode with `MAILER_MODE=capture`: `node tools/launch-kit-admin.mjs listCapturedMails --param slug=<slug>`, take the `/marketing/confirm/<token>` link from `body`, GET it (200, a form with a button), then POST the same URL (the button). A send error shows in `docker compose logs launch-kit`, while lead capture still answers 200.

Check after the confirm: `getSegment --param slug=<slug> --param id=<segment id>` lists the contact with `consent_source` `lead_capture_double_opt_in`.

## 7. Contacts

```sh
node tools/launch-kit-admin.mjs listContacts --param slug=<slug>
node tools/launch-kit-admin.mjs createContact --param slug=<slug> --json '{"email": "<address>", "name": "<name>"}'
node tools/launch-kit-admin.mjs addSegmentContact --param slug=<slug> --param id=<segment id> --json '{"contact_id": "<contact id>"}'
```

Admin-created and imported contacts skip double opt-in: add only people who consented. `addSegmentContact` starts the segment's `segment.added` flows, again on every repeat.

Import: segments by UUID, not name. Emails are not validated. Show the human the count and the segments; run only on their yes:

```sh
node tools/launch-kit-admin.mjs importContacts --param slug=<slug> --confirm --json '{
  "contacts": [{"email": "alice@example.com", "name": "Alice"}],
  "segment_ids": ["<segment id>"], "trigger_flows": false
}'
```

`trigger_flows: true` starts welcome flows for every imported member. The answer reports `imported` and `skipped` (existing emails).

Remove a member or delete a contact only after the human's yes: `removeSegmentContact --param slug=<slug> --param id=<segment id> --param contactId=<contact id> --confirm`, `deleteContact --param slug=<slug> --param id=<contact id> --confirm`. Check with `getContact`.

Next: `launch-kit-mail` for welcome flows and campaigns.
