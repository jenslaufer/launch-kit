<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
    <img src="docs/images/logo.svg" alt="Launch Kit" width="320">
  </picture>
</h1>

**Sign-in and email marketing for all your apps, from one server you own.**

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)

![Your apps send users to Launch Kit to sign in and get a signed token back; landing pages send new contacts; you manage it through the admin UI or AI agents. Inside, every app has its own tenant with sign-in and email. Mails go out through your SMTP provider.](docs/images/how-it-works.svg)

Every new app needs a login, and soon a way to mail its users. Launch Kit does
both once, for all of them. Each app or customer gets a **tenant**: its own
users, keys, contacts, mails and login design, separate from all others.

1. **Sign-in.** Your app sends users to the login page and gets a signed token back (OpenID Connect). It never sees a password.
2. **Email.** Landing pages and apps add contacts; Launch Kit sends them campaigns and automated mails through your SMTP provider.
3. **Control.** Everything the admin UI does is an API call, so scripts and AI agents can do it too.

## Features

| Sign-in | Email | Operation |
|---|---|---|
| OIDC with PKCE, refresh and service tokens | Contacts, segments, campaigns | One Go binary, SQLite, Docker images |
| Sign-up with verified email, password reset | Double opt-in forms for landing pages | Admin UI in English and German |
| Single sign-on across a tenant's apps | Flows in YAML: send, wait, branch, webhook | One OpenAPI spec for every endpoint |
| Google login, two-factor codes (TOTP) | Open and click tracking with consent | Audit log, rate limits, encrypted keys |
| API keys your users create for scripts and agents | | |
| Branding per tenant | Suppression of bounces and complaints | [Plugin for coding agents](#start-with-your-coding-agent) |

Your app relies on standard OIDC only, so you can move to Keycloak, Auth0 or
another provider later.

## Start with your coding agent

The Launch Kit plugin teaches your agent to set up an instance, connect your
apps and send mails. Install it once, here in Claude Code:

```text
/plugin install launch-kit --marketplace jenslaufer/launch-kit
```

(Older than 2.1.275, or another agent? See the [agent guide](docs/agents.md).)
Then tell your agent what you want:

> Set up Launch Kit in local test mode on this machine.

> Set up Launch Kit in production on the server I reach with `ssh user@host`.

> Connect this app to Launch Kit.

It asks before it changes a server and never prints passwords. The plugin also
works in Codex, Copilot, VS Code, Gemini CLI and Cursor.

## Start by hand

You need Docker with Compose v2 and `openssl`.

```bash
git clone https://github.com/jenslaufer/launch-kit.git
cd launch-kit
cp .env.example .env
# The backend refuses to start with default passwords or without keys.
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do
  sed -i.bak "s/^$k=$/$k=$(openssl rand -hex 32)/" .env
done
rm .env.bak   # sed -i.bak works with GNU and BSD (macOS) sed
docker compose up --build
```

Open http://localhost:3000 and log in as `admin@launch-kit.local` with the
`ADMIN_PASSWORD` from `.env` (open the file; do not paste the password into a
chat or shared terminal). Mails go out once you set `SMTP_HOST` or a tenant's
own SMTP server; until then the log shows recipient and subject. If you keep the instance,
[back up its keys](docs/deployment.md#backups).

To see an app that signs in through Launch Kit, start the
[demo app](docs/development.md#demo-app).

## Next steps

| I want to … | Read |
|---|---|
| run it on a server with HTTPS | [Production setup](deploy/README.md) |
| see what my agent can do with it | [Agent guide](docs/agents.md) |
| connect my app or landing page | [Integration guide](docs/integration.md) |
| look up a setting, SMTP, keys, two-factor sign-in | [Deployment guide](docs/deployment.md) |
| call the API or write a flow | [API reference](docs/api.md), [OpenAPI spec](backend/openapi.yaml) |
| change the code | [Developer guide](docs/development.md), [CONTRIBUTING.md](CONTRIBUTING.md) |

Found a vulnerability? Please report it privately, see [SECURITY.md](SECURITY.md).

## License

[AGPL-3.0](LICENSE) © Solytics GmbH. If you offer a modified Launch Kit to users over a network,
the AGPL requires you to publish your changes under the same license. A commercial license
without that obligation is available from Solytics GmbH (solytics.de).
