---
name: launch-kit-mail
description: Write mail templates, send campaigns to a segment, and automate mails with flows and events. Use when asked to "send a newsletter", "create a mail template", "set up a welcome sequence", "add an autoresponder", "fire an event from my app", or "check campaign stats".
---

# Mail

All commands run from the repo root with `.env.agent` set up (see `.env.agent.example`). Installed as a plugin or extension instead of a clone, the tool sits two folders above this skill's folder: use `<skill folder>/../../tools/launch-kit-admin.mjs` in place of `tools/launch-kit-admin.mjs`. Keep the env file outside any project so no commit picks it up: `mkdir -p ~/.config/launch-kit; test -e ~/.config/launch-kit/.env.agent || cp <skill folder>/../../.env.agent.example ~/.config/launch-kit/.env.agent; chmod 600 ~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set). The tool finds it there when the working directory has no `.env.agent`; `.env.agent` below means that file, and never create one in the user's project. `<slug>` is the tenant slug. A mail is the content; campaigns and flow `send` steps reference it.

## 1. Sender

The sender address comes from the tenant's SMTP settings (`smtp_from`, `smtp_from_name`) or else the server's `SMTP_FROM`. The mail's `from_name` and `from_email` fields are stored but not used for delivery. Without `SMTP_HOST` and tenant SMTP the server only logs mails. Tenant SMTP: `launch-kit-tenant`.

## 2. Template

```sh
node tools/launch-kit-admin.mjs createMail --param slug=<slug> --json '{
  "slug": "welcome", "subject": "Welcome!",
  "html_body": "<p>Hi {{.Name}},</p><p>Thanks for joining.</p><p><a href=\"{{.UnsubscribeURL}}\">Unsubscribe</a></p>"
}'
```

`slug`, `subject` and `html_body` are required; the slug matches `^[a-z0-9]+(-[a-z0-9]+)*$` and is unique per tenant (409). Variables (docs/api.md, "Email Template Variables"):

| Variable | Works in |
|---|---|
| `{{.Name}}`, `{{.Email}}`, `{{.UnsubscribeURL}}`, `{{.Attr.<key>}}` | campaigns and flows |
| `{{.TrackingPixelURL}}`, `{{.InviteURL}}` | campaigns only; in flow mails they stay literal text |
| `{{.ConfirmURL}}` | a segment's confirmation mail only (`launch-kit-leads`) |

Never remove the `{{.UnsubscribeURL}}` link. Launch Kit adds only a `List-Unsubscribe` header, not a visible link. Unsubscribed contacts get no campaign or flow mail.

Tracking is automatic: links are rewritten for click tracking, an open pixel is appended. Opens and clicks count only for contacts with the property `tracking_consent=true`. In an `href`, use an attribute only as a `_url` key or as an ID after a fixed path (`https://example.com/r/{{.Attr.result_id}}`).

Edit with `updateMail --param slug=<slug> --param id=<mail id> --json '{"subject": "..."}'` (only sent fields change). Check: `getMail --param slug=<slug> --param id=<mail id>`.

## 3. Attachments (campaigns only)

Needs S3 on the server (`S3_BUCKET`, deploy/.env.example). The human uploads the file to the bucket under `tenants/<tenant id>/` (`tenant_id` shows in `listMails`). Register it by JSON, not upload:

```sh
node tools/launch-kit-admin.mjs createAttachment --param slug=<slug> --json '{
  "s3_key": "tenants/<tenant id>/guide.pdf", "filename": "guide.pdf", "content_type": "application/pdf"
}'
```

Then `updateMail ... --json '{"attachment_ids": ["<attachment id>"]}'`. Flow mails send no attachments: link the file instead. At most 10 MB in total. Without S3 configured, campaigns drop attachments silently.

## 4. Campaign

```sh
node tools/launch-kit-admin.mjs createCampaign --param slug=<slug> --json '{"mail_id": "<mail id>", "segment_ids": ["<segment id>"]}'
```

The campaign starts as `draft`. Count the recipients: run `getSegment --param slug=<slug> --param id=<segment id>` for each segment and count distinct contacts with `unsubscribed: false`. Send a test first: a segment holding only the human's address.

Show the human the subject, segment names and recipient count. **Sending cannot be undone.** Only on their yes:

```sh
node tools/launch-kit-admin.mjs sendCampaign --param slug=<slug> --param id=<campaign id> --confirm
node tools/launch-kit-admin.mjs getCampaignStats --param slug=<slug> --param id=<campaign id>
```

`sendCampaign` answers 202 `sending`; delivery runs in the background. Stats show `total`, `queued`, `sent`, `failed`, `opened`; open rate is `opened / tracking_consented`. Only drafts can be changed (`updateCampaign`) or deleted.

## 5. Flows (autoresponders, sequences)

Grammar: docs/api.md, "Flow grammar". Every `send` slug must exist first.

```sh
node tools/launch-kit-admin.mjs createFlow --param slug=<slug> --json '{
  "yaml_definition": "flow: welcome-series\ntrigger: segment.added(waitlist-de)\nsteps:\n  - send: welcome\n  - wait: 3d\n  - send: tips\n",
  "description": "Welcome sequence"
}'
```

Triggers: `segment.added(<segment name>)` (a confirmed lead, admin add, import with `trigger_flows`) or `event(<name>)`. The flow starts as `draft`. Show the human the YAML and which segment or event triggers it. Only on their yes:

```sh
node tools/launch-kit-admin.mjs activateFlow --param slug=<slug> --param id=<flow id> --confirm
node tools/launch-kit-admin.mjs listFlowEnrollments --param slug=<slug> --param id=<flow id>
```

Check: after a test contact joins, an enrollment appears; the executor runs every 30 seconds. `pauseFlow` freezes enrollments. A step change while enrollments are active answers 409: pause and let them finish first. `deleteFlow` needs a paused or draft flow and `--confirm`.

## 6. Events from an app

Admin test: `fireEvent --param slug=<slug> --json '{"contact_id": "<contact id>", "event": "purchase"}'`.

An app uses a service token from a confidential client. Ask the human where the secret file goes, then:

```sh
node tools/launch-kit-admin.mjs createClient --param slug=<slug> --secret-out <file> \
  --json '{"name": "<app> events", "redirect_uris": ["https://<app host>/callback"], "can_use_admin_api": true}'
```

`redirect_uris` is required even here. The app reads `CLIENT_ID` and `CLIENT_SECRET` from that file and calls:

```sh
curl -s -u "$CLIENT_ID:$CLIENT_SECRET" -d grant_type=client_credentials <LAUNCH_KIT_URL>/t/<slug>/auth/token
curl -s -X POST <LAUNCH_KIT_URL>/t/<slug>/marketing/events -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"contact_id": "<contact id>", "event": "purchase"}'
```

Event names match `^\w[\w-]*$`. Answer: `{"status":"ok"}`; an unknown contact answers 400.

## 7. Notifications

`notify: <team>` steps write entries: `listNotifications --param slug=<slug> --param team=<team>`.

Next: `launch-kit-leads` to fill segments.
