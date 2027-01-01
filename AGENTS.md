# Launch Kit

Multi-tenant OIDC identity provider and email marketing server. Go backend (SQLite), Vue 3 admin UI. Everything else: [README.md](README.md).

## Commands

- `cd backend && go vet ./... && go test ./... -count=1` — backend tests.
- `cd frontend && npm ci && npm test` — Vitest unit tests.
- `node --test tools/*.test.mjs` — tests of the operator tool (no deps, Node 22+).
- E2E runs against the built Docker images: [docs/development.md](docs/development.md#running-tests).

## Rules

- The API contract is `backend/openapi.yaml` (served at `/platform/openapi.yaml`). Change it in the same PR as the handler. Why: `tools/launch-kit-admin.mjs` and the skills read their routes from it.
- Every query of tenant data filters by the tenant. Add a test that tenant B cannot read or change tenant A's rows ([CONTRIBUTING.md](CONTRIBUTING.md)).
- Never log or print secrets, tokens or passwords.
- Never rotate `SIGNING_KEY` on a running instance. Why: every click link in already sent mails stops working.

## Operate an instance

- Skills in `skills/` (Agent Skills standard; `.agents/skills` and `.claude/skills` link there): `launch-kit-setup`, `launch-kit-tenant`, `launch-kit-app`, `launch-kit-leads`, `launch-kit-mail`, `launch-kit-ops`. Each is plain steps; follow them by hand if your agent cannot load skills. Keep their commands in step with `tools/` and the spec.
- The repo root is also a plugin: `plugin.json` (Agent Plugins: Codex, Copilot, Cursor, VS Code), `.claude-plugin/` (Claude Code), `gemini-extension.json` (Gemini CLI), marketplaces in `.claude-plugin/` and `.agents/plugins/`. Skills must stay in root `skills/`: Agent Plugins and Gemini read only that path. Bump `version` in `plugin.json` and `gemini-extension.json` together when skills or `tools/` change: Codex and Gemini update by version.
- `tools/launch-kit-admin.mjs <operationId>` calls one admin operation. It authenticates as a platform-tenant client with `platform:admin`, or else as the platform admin, from `.env.agent` (mode 600, git-ignored, from `.env.agent.example`) or, without one here, `~/.config/launch-kit/.env.agent`, which Compose never loads. Deletes, sends, flow activation, secret rotation, manual suppressions, client capabilities and tenant, user or client updates need `--confirm`: ask the human first.
