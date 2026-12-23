# Agent Guide

Coding agents can set up Launch Kit, connect apps and write mails. They use the
skills in [`skills/`](../skills/) and the admin tool
[`tools/launch-kit-admin.mjs`](../tools/launch-kit-admin.mjs).

## Install the plugin

The plugin brings the skills and the admin tool to any project: to set up a new
instance, connect the app you work on, or manage a running one. Keep the credentials in
`~/.config/launch-kit/.env.agent` (or `$XDG_CONFIG_HOME/launch-kit/.env.agent`;
mode 600): the tool reads them there when the working directory has no
`.env.agent`, so they never sit in a project you commit.

| Agent | Install |
|---|---|
| Claude Code | `/plugin install launch-kit --marketplace jenslaufer/launch-kit` (before 2.1.275: `/plugin marketplace add jenslaufer/launch-kit`, then `/plugin install launch-kit@launch-kit`) |
| OpenAI Codex | `codex plugin marketplace add jenslaufer/launch-kit`, then `codex plugin add launch-kit@launch-kit` |
| GitHub Copilot CLI | `copilot plugin marketplace add jenslaufer/launch-kit`, then `copilot plugin install launch-kit@launch-kit` |
| VS Code (Copilot agent mode) | Command palette: *Chat: Install Plugin from Source*, enter `https://github.com/jenslaufer/launch-kit` |
| Gemini CLI | `gemini extensions install https://github.com/jenslaufer/launch-kit` |
| Cursor | *Customize → Plugins*, add from GitHub repository `jenslaufer/launch-kit` |

Inside a clone, agents may list the skills twice (project and plugin); either copy works.

## Set up an instance

Install the plugin, or clone the repo and open it in your agent. Then paste this
prompt and pick one target:

```text
Set up Launch Kit in production on <this server | the server I reach with ssh user@host>. Use the launch-kit-setup skill (or follow its steps in skills/ if you cannot load skills). Ask me for the domain, the admin email and the SMTP provider; I type passwords into the env files myself. Ask me before every change to the host. Never print secrets.
```

For a local test instance, write "Set up Launch Kit in local test mode on this
machine" instead. The skill clones the repo if needed, builds the images, starts
them and connects the admin tool.

## Skills

| Skill | Use it for |
|---|---|
| `launch-kit-setup` | a new instance, local or on a server |
| `launch-kit-tenant` | tenants, SMTP, branding |
| `launch-kit-app` | OIDC clients for your apps |
| `launch-kit-leads` | opt-in forms, segments, contacts |
| `launch-kit-mail` | mails, campaigns, flows |
| `launch-kit-ops` | backup, update, key rotation, export |

Agents that look in `.agents/skills` or `.claude/skills` find them through
symlinks. Agents without skill support can follow the steps by hand.

## Credentials

The admin tool reads `.env.agent` (mode 600, git-ignored, from
`.env.agent.example`). It signs in as a client with the `platform:admin`
[capability](deployment.md#scoped-tokens-for-the-admin-tool-and-relays), or as
the platform admin. Deletes, sends and changes that can lock people out need
`--confirm`, and the agent asks you first.

## Without the skills

A running instance describes itself: `GET /llms.txt` is the entry point for
agents, `GET /platform/openapi.yaml` lists every endpoint.
