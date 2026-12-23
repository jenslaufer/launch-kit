---
name: launch-kit-setup
description: Set up a new Launch Kit instance, either locally for testing or on a production server with Caddy and pinned images, then connect the admin tool. Use when asked to "set up launch kit", "install launch kit", "deploy launch kit to a server", "run launch kit locally", or "connect the launch kit admin tool".
---

# Set up Launch Kit

This skill sets up new instances only. To update, change or repair one that exists, use `launch-kit-ops`.

This skill works in a clone of the repo: it uses the Compose files, `deploy/` and `tools/`. Run every command from the clone's root. Step 1 finds or creates the clone; never work in the plugin's or extension's own folder, because an update replaces it together with your env files.

Many agents reset the shell to the start folder after each call. Then a relative path hits the wrong project: start every call with `cd <clone> || exit 1`, with the clone's absolute path for `<clone>`, also inside `ssh`. For production on this machine `<clone>` is `/opt/launch-kit` in every step.

`sed -i.bak` works with GNU and BSD (macOS) sed, but its `.bak` file holds the same secrets: remove it after every edit (`rm -f .env.bak deploy/.env.bak .env.agent.bak`).

Never print secrets. Generate them into the env file without echoing, or let the human type them. Never overwrite a key that already holds a value: a lost `SMTP_ENCRYPTION_KEY` or `KEY_ENCRYPTION_KEY` makes stored SMTP passwords or signing keys unreadable.

## 1. Preflight

- Ask the human: local test mode (step 2) or production (step 3)? Production runs on this machine or on a server the agent reaches with `ssh user@host`. Over ssh, run steps 3 to 6 on the server, inside its checkout (`ssh user@host 'cd /opt/launch-kit && <command>'`; the steps use paths relative to the clone's root) and step 7 on the agent's machine. Every `ssh user@host` here stands for the human's own ssh command, with its key options or `~/.ssh/config` alias.
- On the machine that runs Launch Kit: `docker --version && docker compose version` (Compose v2) and `openssl version`, `git --version` and `curl --version` work. A server needs nothing else.
- On the machine that runs `tools/launch-kit-admin.mjs` (step 7): `node --version` prints 22 or newer.
- On the agent's machine: get the clone. `r=$(git rev-parse --show-toplevel) && test -f "$r/deploy/deploy.sh" && test -f "$r/tools/launch-kit-admin.mjs" && echo "$r"` prints the clone's root if you already stand in one; use it for local test mode and for a server over ssh. Otherwise propose `~/launch-kit` to the human (`/opt/launch-kit` for production on this machine) and clone there, never inside the project the human has open:

  ```sh
  git clone https://github.com/jenslaufer/launch-kit.git ~/launch-kit && cd ~/launch-kit
  ```

  `/opt` belongs to root on most hosts. If the clone fails there, ask the human to create the directory and give your user ownership; do not reach for `sudo` yourself.
- Check that nothing is set up yet, in every clone you use and for production always in `/opt/launch-kit`, on this machine or over ssh: `ls .env deploy/.env .env.agent` must find none of them.
  - `.env` or `deploy/.env` exists: an instance lives here. Stop, change nothing and tell the human. To work on it, use `launch-kit-ops`; if only the admin tool is missing, do steps 7 and 8. Only if the human confirms that the instance never started, finish its setup: the steps keep every filled key.
  - `.env.agent` exists: it holds the credentials of another instance. Leave it alone.
  - For a second instance, clone into a new, empty directory and start this list again there. In step 2 give it its own port, image names and Compose project (`-p`).

## 2. Local test mode

Uses the repo-root `docker-compose.yml`; it builds both images.

```sh
cd <clone> || exit 1
test -e .env || cp .env.example .env
chmod 600 .env
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i.bak "s|^$k=\$|$k=$(openssl rand -hex 32)|" .env; done
sed -i.bak "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" .env
rm -f .env.bak
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do echo "$k $(grep -c "^$k=." .env)"; done
```

Each key must print `1`. The copy skips an existing file and the `sed` fills only empty lines, so a rerun keeps existing keys.

- Port 3000 busy (`ss -ltn | grep ':3000 '`)? Pick a free port, e.g. 13000. In `.env` set `EXTERNAL_PORT=13000`, `ISSUER_URL=http://localhost:13000`, `CORS_ORIGINS=http://localhost:13000`. Edit the existing lines; never append a second one.
- The build tags the images `ghcr.io/solytics/launch-kit*:latest`. Another local stack may use the same tags. Give this stack its own image names in a `docker-compose.override.yml` in the repo root (git-ignored; Compose loads it without `-f`).
- Docker's address pools run out after about 30 networks. Count them before the first `up`: `docker network ls -q | wc -l`. Near 30, or on `all predefined address pools have been fully subnetted`, pin a free /24 in the same override. Pick one no other network uses: `docker network inspect $(docker network ls -q) -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}'`. Then set `TRUSTED_PROXIES` in `.env` to that subnet: the default `172.16.0.0/12` no longer covers the Nginx container.

```yaml
# docker-compose.override.yml
services:
  launch-kit: {image: lk-local-backend:dev}
  frontend: {image: lk-local-frontend:dev}
networks:   # only when the pools run out
  default: {ipam: {config: [{subnet: 10.201.7.0/24}]}}
```

Local tests read mails through the API instead of a mailbox: set `MAILER_MODE=capture` in `.env` (uncomment the existing line). `listCapturedMails --param slug=<slug>` then returns every sent mail with its body, so you can open confirmation and invite links. Never set it in production.

Use your own Compose project name, so the stack does not collide with another checkout:

```sh
COMMIT=$(git rev-parse --short HEAD) docker compose -p launch-kit-local up -d --build
```

Use the same `-p` for every later `docker compose` command. The platform admin is `ADMIN_EMAIL` (`admin@launch-kit.local`), tenant `default`. Without `SMTP_HOST` and without capture mode, mails go to the log with recipient and subject only. Continue with step 5.

Teardown: `docker compose -p launch-kit-local down -v`, then `docker image rm lk-local-backend:dev lk-local-frontend:dev` if you set own image names.

## 3. Production: `deploy/.env`

**Ask the human first**: this step creates `/opt/launch-kit` and its env file on the server. Run it there, in a clone at `/opt/launch-kit` (`git clone https://github.com/jenslaufer/launch-kit.git /opt/launch-kit`, unless step 1 already made it).

```sh
cd /opt/launch-kit || exit 1
test -e deploy/.env || cp deploy/.env.example deploy/.env
chmod 600 deploy/.env
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i.bak "s|^$k=\$|$k=$(openssl rand -hex 32)|" deploy/.env; done
sed -i.bak "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" deploy/.env
rm -f deploy/.env.bak
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do echo "$k $(grep -c "^$k=." deploy/.env)"; done
```

Each key must print `1`. Then ask the human for:

- `DOMAIN`: the public host, e.g. `auth.example.com`. For a test without a domain, `<server ip>.sslip.io` resolves to the server by itself.
- `ADMIN_EMAIL`: an address the human controls. Never invent one.
- SMTP: `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_FROM`, `SMTP_FROM_NAME`. The human types `SMTP_PASSWORD` into `deploy/.env` themselves; check with `grep -c '^SMTP_PASSWORD=.' deploy/.env`. Password reset and email verification need SMTP. Blank `SMTP_*` is valid: mails then only go to the log, and verification and reset do not work until SMTP is set.

Edit the existing lines; never append a second one:

```sh
sed -i.bak "s|^DOMAIN=.*|DOMAIN=<domain>|" deploy/.env
sed -i.bak "s|^ADMIN_EMAIL=.*|ADMIN_EMAIL=<email>|" deploy/.env
sed -i.bak "s|^SMTP_HOST=.*|SMTP_HOST=<host>|" deploy/.env   # same for SMTP_PORT, SMTP_USER, SMTP_FROM, SMTP_FROM_NAME
rm -f deploy/.env.bak
```

If a value holds `&`, `|`, `\`, `$`, `` ` `` or `"`, use single quotes and escape `&`, `|` and `\` with a backslash: `sed -i.bak 's|^SMTP_FROM_NAME=.*|SMTP_FROM_NAME=Acme \& Co|' deploy/.env`.

Tell the human now: copy `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY` from `deploy/.env` into a secret store off this host, apart from the backups. Wait for their confirmation.

## 4. Production: pin the version and deploy

Pin the release tag `v1.2.0`:

```sh
sed -i.bak "s|^LAUNCH_KIT_VERSION=.*|LAUNCH_KIT_VERSION=v1.2.0|" deploy/.env && rm -f deploy/.env.bak
```

A newer release, or a newer commit on main as `sha-<7 hex>`, also works if GHCR has it for both images. List the published tags (curl and grep only):

```sh
for r in launch-kit launch-kit-frontend; do
  T=$(curl -s "https://ghcr.io/token?scope=repository:jenslaufer/$r:pull" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
  echo "$r: $(curl -s -H "Authorization: Bearer $T" "https://ghcr.io/v2/jenslaufer/$r/tags/list?n=1000" | grep -o '"v\{0,1\}[0-9][^"]*"' | tr '\n' ' ')"
done
```

Replace `'"v\{0,1\}[0-9][^"]*"'` with `'"sha-<7 hex>"'` to check one commit. Pin only a tag both lines show.

**Ask the human first** before each host change below:

- DNS: an A record for `DOMAIN` points at this server. Check `getent ahostsv4 <domain>` against the server's IP.
- Firewall: Let's Encrypt must reach ports 80 and 443 from outside. If a host firewall is active (`ufw status`, or a cloud firewall in the provider's panel), open 80/tcp, 443/tcp and 443/udp. With ufw, Docker's published ports also need route rules, because Docker's forwarding chain drops what ufw does not allow:

  ```sh
  ufw allow 80/tcp && ufw allow 443/tcp && ufw allow 443/udp
  ufw route allow proto tcp from any to any port 80
  ufw route allow proto tcp from any to any port 443
  ufw route allow proto udp from any to any port 443
  ```

- Caddy: `deploy/docker-compose.prod.yml` runs its own Caddy on ports 80 and 443 and passes it `DOMAIN` from `deploy/.env`. Another proxy on those ports (`ss -ltn | grep -E ':(80|443) '`) blocks it; the human decides.

Then deploy:

```sh
cd deploy && ./deploy.sh
```

It pulls both images, recreates them and waits for health. Caddy fetches the TLS certificate on the first request.

From a machine other than the server, check port 80: `curl -sI http://<domain>/` answers with a redirect to `https://`. A timeout means a firewall still blocks it.

## 5. Check the instance

```sh
curl -s <base-url>/platform/health
```

It prints `{"commit":"<7 hex>","status":"ok"}` with HTTP 200. Base URL: `http://localhost:<EXTERNAL_PORT>` locally, `https://<domain>` in production. In production, Caddy needs 1–2 minutes for the first certificate. Retry for 2 minutes before you call it failed:

```sh
for i in $(seq 1 24); do curl -fsS <base-url>/platform/health && break; sleep 5; done
```

The commit is the image's build commit:

- Locally it is `git rev-parse --short HEAD` of the clone (passed as `COMMIT=` at build time).
- In production it is the commit of the pinned tag: `<7 hex>` for `sha-<7 hex>`; for a release tag `git rev-parse --short=7 '<tag>^{commit}'`.

On failure read `docker compose logs launch-kit` (production: `docker compose -f docker-compose.prod.yml logs launch-kit` in `deploy/`; `logs caddy` for certificate errors); `launch-kit-ops` lists the startup errors.

## 6. Backups (production)

`deploy/backup.sh` writes a checked SQLite snapshot. Without a usable host `sqlite3` it runs one in a container and pulls `keinos/sqlite3:latest` on first use (override with `SQLITE_IMAGE`). **Ask the human first** before adding the cron line; it changes the host. On a yes, add with `crontab -e` (adjust paths; keep the target off-host or on a separate volume):

```cron
0 3 * * * RETENTION_DAYS=14 /opt/launch-kit/deploy/backup.sh /mnt/backups >> /var/log/launch-kit-backup.log 2>&1
```

Check: run `deploy/backup.sh` once by hand; it creates the target directory and prints `Backup complete: ...`. Backups on the same host die with the host: copy them off-host, e.g. with `rsync` or `scp` pulled from another machine.

## 7. Connect the admin tool

On the machine where the agent works, in the repo root:

```sh
cd <clone> || exit 1
test -e .env.agent || cp .env.agent.example .env.agent
chmod 600 .env.agent
grep '^LAUNCH_KIT_URL=' .env.agent
```

The URL must be empty or this instance's. Another URL means another instance's credentials: stop and use a new clone (step 1).

Set `LAUNCH_KIT_URL` (base URL, no trailing slash), `LAUNCH_KIT_TENANT` (`DEFAULT_TENANT`, normally `default`) and `LAUNCH_KIT_ADMIN_EMAIL` (`ADMIN_EMAIL`). Fill the existing lines with `sed -i.bak "s|^KEY=.*|KEY=<value>|" .env.agent`; never append. Passwords never go on a command line: the human types `TENANT_ADMIN_PASSWORD` and `SMTP_PASSWORD` into their existing lines themselves.

The human copies `ADMIN_PASSWORD` from the server's env file into `LAUNCH_KIT_ADMIN_PASSWORD=` themselves. If the human allows it, copy it without printing it: define the filter, then run the one pipeline that fits, in the same shell call. The filter writes the value into the existing line and handles any character.

```sh
cd <clone> || exit 1
fill_admin_pw() { cut -d= -f2- | node -e '
const fs = require("fs"), f = ".env.agent", v = fs.readFileSync(0, "utf8").replace(/\r?\n$/, "");
if (!v) { console.error("no ADMIN_PASSWORD found, .env.agent unchanged"); process.exit(1); }
fs.writeFileSync(f, fs.readFileSync(f, "utf8").replace(/^LAUNCH_KIT_ADMIN_PASSWORD=.*$/m, () => "LAUNCH_KIT_ADMIN_PASSWORD=" + v));'; }
grep -m1 '^ADMIN_PASSWORD=' .env | fill_admin_pw                                         # local test mode
grep -m1 '^ADMIN_PASSWORD=' deploy/.env | fill_admin_pw                                  # production, same machine
ssh user@host "grep -m1 '^ADMIN_PASSWORD=' /opt/launch-kit/deploy/.env" | fill_admin_pw  # production over ssh
```

Never run a `grep '^ADMIN_PASSWORD='` without the filter: it prints the password.

Check only: `grep -c '^LAUNCH_KIT_ADMIN_PASSWORD=.' .env.agent` prints `1`.

Later the tool can use a client token instead of this password (`launch-kit-ops`, section 9).

## 8. Final check

```sh
cd <clone> || exit 1
node tools/launch-kit-admin.mjs listTenants
```

It prints a JSON array that holds the platform tenant (slug = `DEFAULT_TENANT`). `login failed: status 401`: wrong email or password in `.env.agent`.

Installed as a plugin or extension? The other skills then run in any project and read `~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set). Move the file there, so the admin password lives in one place; keep an existing file, which may belong to another instance:

```sh
cd <clone> || exit 1
d="${XDG_CONFIG_HOME:-$HOME/.config}/launch-kit"
mkdir -p "$d"
test -e "$d/.env.agent" || cp -p .env.agent "$d/.env.agent"
cmp .env.agent "$d/.env.agent" && rm -f .env.agent .env.agent.token && echo moved
```

`moved`: from then on `.env.agent` in the other skills means that file, and the tool finds it from the clone too. Not `moved`: the plugin already manages another instance and keeps doing so. Tell the human, and pass `--agent-env <clone>/.env.agent` to every tool command for the new instance, in the other skills too.

Next: `launch-kit-tenant`, `launch-kit-ops`.
