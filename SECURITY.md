# Security Policy

Launch Kit handles sign-ins, tokens and mailing lists for several tenants at
once. We take reports seriously and fix confirmed issues first.

## Report a vulnerability

**Do not open a public issue, pull request or discussion.**

Report privately through GitHub:
[Security → Report a vulnerability](../../security/advisories/new).
Only the maintainers see the report.

Please include:

- the affected endpoint, file or version (commit SHA)
- steps to reproduce, ideally a `curl` sequence or a failing Go test
- the impact you expect (for example: tenant A reads tenant B's contacts)

## What happens next

- We confirm receipt within 3 working days.
- We assess the report and tell you our severity rating within 10 working days.
- We fix critical and high findings before anything else and publish a
  GitHub Security Advisory with the release that fixes them. We credit you
  there unless you ask us not to.

Please give us 90 days, or until a fix ships, before you disclose details.

## Scope

In scope: everything in this repository — the Go backend (`backend/`), the
admin UI (`frontend/`), the Docker and deployment files (`deploy/`,
`docker-compose.yml`).

Out of scope: the demo app in `example/` (deliberately insecure local
defaults), findings that need `DEV_MODE=1`, missing rate limits on endpoints
the docs call unlimited, and denial of service by sheer traffic.

## Testing

Test against your own instance (`docker compose up`, see README). Do not test
against instances you do not operate, and never access other people's data.

## Supported versions

Only the latest commit on `main` gets security fixes.
