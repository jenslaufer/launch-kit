import { test, before, after, beforeEach } from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { execFile } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { OPERATIONS, needsConfirm, redact, setPath } from './launch-kit-admin.mjs'

const CLI = fileURLToPath(new URL('./launch-kit-admin.mjs', import.meta.url))
const TOKEN = 'fake-admin-token-77'
const PASSWORD = 'fake-password-4411'
const SECRET = 'fake-client-secret-9f3a'
const SMTP_PW = 'fake-smtp-pass-5150'

let server, base, requests, respond, logins, dir

before(async () => {
  server = http.createServer(async (req, res) => {
    let raw = ''
    for await (const c of req) raw += c
    if (req.url === '/t/default/auth/token') {
      const [id, secret] = Buffer.from((req.headers.authorization || '').replace(/^Basic /, ''), 'base64').toString().split(':')
      logins.push({ grant: new URLSearchParams(raw).get('grant_type'), id, body: raw })
      const ok = id === 'tool-client' && secret === SECRET
      res.writeHead(ok ? 200 : 401, { 'content-type': 'application/json' })
      return res.end(ok ? JSON.stringify({ access_token: TOKEN, token_type: 'Bearer', expires_in: 3600 })
        : JSON.stringify({ error: 'invalid_client', error_description: 'invalid client credentials' }))
    }
    if (req.url === '/t/default/auth/login') {
      logins.push(JSON.parse(raw))
      const ok = JSON.parse(raw).password === PASSWORD
      res.writeHead(ok ? 200 : 401, { 'content-type': 'application/json' })
      return res.end(ok ? JSON.stringify({ access_token: TOKEN, token_type: 'Bearer', expires_in: 3600 })
        : JSON.stringify({ error: 'invalid_grant', error_description: 'invalid credentials' }))
    }
    requests.push({ method: req.method, url: req.url, body: raw, auth: req.headers.authorization })
    const [code, body, type = 'application/json'] = respond(req)
    res.writeHead(code, { 'content-type': type })
    res.end(body)
  })
  await new Promise((r) => server.listen(0, '127.0.0.1', r))
  base = `http://127.0.0.1:${server.address().port}`
})
after(() => server.close())
beforeEach(() => {
  requests = []
  logins = []
  respond = () => [200, '{"ok":true}']
  dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lk-admin-'))
  writeAgentEnv({})
})

function writeAgentEnv(over) {
  const vals = { LAUNCH_KIT_URL: base, LAUNCH_KIT_TENANT: 'default', LAUNCH_KIT_ADMIN_EMAIL: 'admin@example.com', LAUNCH_KIT_ADMIN_PASSWORD: PASSWORD, SMTP_PASSWORD: SMTP_PW, ...over }
  const file = path.join(dir, '.env.agent')
  fs.writeFileSync(file, Object.entries(vals).map(([k, v]) => `${k}=${v}`).join('\n') + '\n', { mode: 0o600 })
  fs.chmodSync(file, 0o600)
  return file
}

function run(args) {
  return new Promise((resolve) => {
    execFile('node', [CLI, ...args, '--agent-env', path.join(dir, '.env.agent')], { cwd: dir }, (err, stdout, stderr) =>
      resolve({ code: err ? err.code : 0, stdout, stderr }))
  })
}

const leaks = (r) => [TOKEN, PASSWORD, SECRET, SMTP_PW].filter((s) => r.stdout.includes(s) || r.stderr.includes(s))

test('operations come from the spec and cover only admin routes', () => {
  assert.deepEqual(OPERATIONS.listTenants, ['GET', '/platform/admin/tenants'])
  assert.deepEqual(OPERATIONS.createClient, ['POST', '/t/{slug}/auth/clients'])
  assert.deepEqual(OPERATIONS.sendCampaign, ['POST', '/t/{slug}/marketing/admin/campaigns/{id}/send'])
  assert.deepEqual(OPERATIONS.listCapturedMails, ['GET', '/t/{slug}/marketing/admin/debug/sent-mails'])
  for (const op of ['login', 'token', 'leadCapture', 'clearCapturedMails', 'flowTick', 'unsubscribe']) assert.equal(OPERATIONS[op], undefined, op)
})

test('deletes, sends and lockout-prone changes need confirm', () => {
  for (const op of ['deleteTenant', 'deleteUser', 'sendCampaign', 'activateFlow', 'rotateClientSecret', 'updateTenant', 'updateUser', 'importTenant', 'createSuppression', 'setClientCapabilities']) assert.ok(needsConfirm(op), op)
  for (const op of ['listTenants', 'createSegment', 'createMail', 'getCampaignStats']) assert.ok(!needsConfirm(op), op)
})

test('redact hides secrets and passwords at any depth', () => {
  const out = redact({ client_id: 'c', client_secret: 's', smtp: { smtp_password: 'p', smtp_host: 'h' }, list: [{ password_hash: 'x' }] })
  assert.deepEqual(out, { client_id: 'c', client_secret: '[redacted]', smtp: { smtp_password: '[redacted]', smtp_host: 'h' }, list: [{ password_hash: '[redacted]' }] })
})

test('call logs in on the default tenant without client_id and sends the bearer', async () => {
  respond = () => [200, '[{"slug":"acme"}]']
  const r = await run(['listSegments', '--param', 'slug=acme', '--param', 'q=a b'])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(logins, [{ email: 'admin@example.com', password: PASSWORD }])
  assert.deepEqual(requests.map((q) => [q.method, q.url, q.auth]), [['GET', '/t/acme/marketing/admin/segments?q=a+b', `Bearer ${TOKEN}`]])
  assert.deepEqual(JSON.parse(r.stdout), [{ slug: 'acme' }])
  assert.deepEqual(leaks(r), [])
})

test('the token is cached next to .env.agent with mode 600 and reused', async () => {
  await run(['listTenants'])
  await run(['listTenants'])
  assert.equal(logins.length, 1)
  const cache = path.join(dir, '.env.agent.token')
  assert.equal(fs.statSync(cache).mode & 0o777, 0o600)
})

test('an expired cached token triggers a new login', async () => {
  fs.writeFileSync(path.join(dir, '.env.agent.token'), JSON.stringify({ url: base, email: 'admin@example.com', token: 'old', exp: Date.now() + 10_000 }), { mode: 0o600 })
  await run(['listTenants'])
  assert.equal(logins.length, 1)
  assert.equal(requests[0].auth, `Bearer ${TOKEN}`)
})

test('a 401 with a cached token logs in again once', async () => {
  fs.writeFileSync(path.join(dir, '.env.agent.token'), JSON.stringify({ url: base, email: 'admin@example.com', token: 'revoked', exp: Date.now() + 3_000_000 }), { mode: 0o600 })
  respond = (req) => (req.headers.authorization === 'Bearer revoked' ? [401, '{"error":"invalid_token"}'] : [200, '[]'])
  const r = await run(['listTenants'])
  assert.equal(r.code, 0, r.stderr)
  assert.equal(logins.length, 1)
})

test('confirm-gated ops refuse before any request', async () => {
  const r = await run(['deleteTenant', '--param', 'id=t1'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /--confirm/)
  assert.equal(requests.length + logins.length, 0)
  const ok = await run(['deleteTenant', '--param', 'id=t1', '--confirm'])
  assert.equal(ok.code, 0, ok.stderr)
  assert.deepEqual(requests.map((q) => [q.method, q.url]), [['DELETE', '/platform/admin/tenants/t1']])
})

test('a looser .env.agent mode is refused', async () => {
  fs.chmodSync(path.join(dir, '.env.agent'), 0o644)
  const r = await run(['listTenants'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /chmod 600/)
  assert.equal(logins.length, 0)
})

test('unknown operation and missing path param fail before login', async () => {
  assert.match((await run(['login'])).stderr, /unknown operation/)
  assert.match((await run(['getTenant'])).stderr, /missing path param id/)
  assert.equal(logins.length, 0)
})

test('createClient output redacts the secret; --secret-out stores id and secret with mode 600', async () => {
  respond = () => [201, JSON.stringify({ client_id: 'cid-1', client_secret: SECRET, name: 'web' })]
  const body = '{"name":"web","redirect_uris":["https://app.example.com/cb"]}'
  const plain = await run(['createClient', '--param', 'slug=acme', '--json', body])
  assert.equal(plain.code, 1)
  assert.match(plain.stderr, /--secret-out/)
  assert.equal(requests.length, 0)
  const pub = await run(['createClient', '--param', 'slug=acme', '--json', '{"name":"spa","public":true,"redirect_uris":["https://app.example.com/cb"]}'])
  assert.equal(pub.code, 0, pub.stderr)
  const out = path.join(dir, 'web.env')
  const r = await run(['createClient', '--param', 'slug=acme', '--json', body, '--secret-out', out])
  assert.equal(r.code, 0, r.stderr)
  assert.equal(fs.readFileSync(out, 'utf8'), `CLIENT_ID=cid-1\nCLIENT_SECRET=${SECRET}\n`)
  assert.equal(fs.statSync(out).mode & 0o777, 0o600)
  assert.equal(JSON.parse(r.stdout).client_secret, '[redacted]')
  assert.match(r.stderr, /web\.env/)
  assert.deepEqual(leaks(r), [])
  assert.deepEqual(leaks(pub), [])
})

test('--secret injects a value from .env.agent at a dotted path', async () => {
  const r = await run(['updateTenant', '--param', 'id=t1', '--confirm', '--json', '{"smtp":{"smtp_host":"mail.example.com"}}', '--secret', 'smtp.smtp_password=SMTP_PASSWORD'])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(JSON.parse(requests[0].body), { smtp: { smtp_host: 'mail.example.com', smtp_password: SMTP_PW } })
  assert.deepEqual(leaks(r), [])
  const missing = await run(['updateTenant', '--param', 'id=t1', '--confirm', '--json', '{}', '--secret', 'smtp.smtp_password=NOPE'])
  assert.match(missing.stderr, /NOPE is not set/)
})

test('--out writes the raw response with mode 600 and prints only its size', async () => {
  respond = () => [200, JSON.stringify({ users: [{ password_hash: 'h' }] })]
  const out = path.join(dir, 'export.json')
  const r = await run(['exportTenant', '--param', 'id=t1', '--out', out])
  assert.equal(r.code, 0, r.stderr)
  assert.equal(fs.statSync(out).mode & 0o777, 0o600)
  assert.deepEqual(JSON.parse(fs.readFileSync(out, 'utf8')), { users: [{ password_hash: 'h' }] })
  assert.doesNotMatch(r.stdout, /password_hash/)
})

test('exportTenant without --out is refused', async () => {
  const r = await run(['exportTenant', '--param', 'id=t1'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /--out/)
})

test('API errors show status and error fields, never the token', async () => {
  respond = () => [409, JSON.stringify({ error: 'conflict', error_description: `tenant slug already exists ${TOKEN}` })]
  const r = await run(['createTenant', '--json', '{"slug":"acme"}'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /status 409 conflict tenant slug already exists/)
  assert.deepEqual(leaks(r), [])
})

test('a failed login names the status but not the password', async () => {
  writeAgentEnv({ LAUNCH_KIT_ADMIN_PASSWORD: 'wrong-pass-0000' })
  const r = await run(['listTenants'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /login failed: status 401/)
  assert.doesNotMatch(r.stderr, /wrong-pass-0000/)
})

test('invalid --json is refused without echoing it', async () => {
  const r = await run(['createTenant', '--json', `{"slug": ${SECRET}`])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /invalid --json/)
  assert.deepEqual(leaks(r), [])
})

test('updateClient to confidential needs --secret-out', async () => {
  const r = await run(['updateClient', '--param', 'slug=acme', '--param', 'id=c1', '--confirm', '--json', '{"public":false}'])
  assert.match(r.stderr, /--secret-out/)
  assert.equal(requests.length, 0)
})

test('--json-file sends the file as body', async () => {
  const f = path.join(dir, 'import.json')
  fs.writeFileSync(f, '{"slug":"acme","users":[]}')
  const r = await run(['importTenant', '--json-file', f, '--confirm'])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(JSON.parse(requests[0].body), { slug: 'acme', users: [] })
})

test('webhook callbacks outside paths: are no commands', () => {
  for (const op of ['flowWebhookPost', 'flowWebhookPut', 'flowWebhookPatch']) assert.equal(OPERATIONS[op], undefined, op)
  assert.deepEqual(OPERATIONS.exportTenant, ['GET', '/platform/admin/tenants/{id}/export'])
})

test('setPath creates arrays before numeric keys', () => {
  const o = {}
  setPath(o, 'users.0.password', 'p')
  assert.deepEqual(o, { users: [{ password: 'p' }] })
})

test('injected secrets are redacted from API errors', async () => {
  respond = () => [400, JSON.stringify({ error: 'invalid_request', error_description: `bad password ${SMTP_PW}` })]
  const r = await run(['updateTenant', '--param', 'id=t1', '--confirm', '--json', '{}', '--secret', 'smtp.smtp_password=SMTP_PASSWORD'])
  assert.equal(r.code, 1)
  assert.deepEqual(leaks(r), [])
})

test('plain http is refused except for localhost', async () => {
  writeAgentEnv({ LAUNCH_KIT_URL: 'http://auth.example.com' })
  const r = await run(['listTenants'])
  assert.equal(r.code, 1)
  assert.match(r.stderr, /https/)
})

test('--secret refuses LAUNCH_KIT_ keys and scrubs echoed values', async () => {
  const r = await run(['createTenant', '--json', '{}', '--secret', 'name=LAUNCH_KIT_ADMIN_PASSWORD'])
  assert.match(r.stderr, /cannot inject/)
  assert.equal(requests.length, 0)
  respond = (req) => [201, JSON.stringify({ name: SMTP_PW })]
  const e = await run(['createTenant', '--json', '{"slug":"x"}', '--secret', 'name=SMTP_PASSWORD'])
  assert.equal(e.code, 0, e.stderr)
  assert.deepEqual(leaks(e), [])
})

test('dot segments are refused as path params', async () => {
  const r = await run(['getTenant', '--param', 'id=..'])
  assert.match(r.stderr, /bad path param/)
})

test('--out prints the warnings of a result but not its secrets', async () => {
  respond = () => [201, JSON.stringify({ tenant_id: 't1', warnings: ['skipped 2 contacts'], clients: [{ client_secret: SECRET }] })]
  const out = path.join(dir, 'import-result.json')
  const r = await run(['importTenant', '--json', '{"slug":"x"}', '--confirm', '--out', out])
  assert.equal(r.code, 0, r.stderr)
  assert.match(r.stdout, /skipped 2 contacts/)
  assert.deepEqual(leaks(r), [])
})

function runIn(cwd, args, env) {
  return new Promise((resolve) => {
    execFile('node', [CLI, ...args], { cwd, env: { ...process.env, ...env } }, (err, stdout, stderr) =>
      resolve({ code: err ? err.code : 0, stdout, stderr }))
  })
}

test('without --agent-env and ./.env.agent the config dir is used', async () => {
  const cfg = path.join(dir, 'cfg')
  fs.mkdirSync(path.join(cfg, 'launch-kit'), { recursive: true })
  fs.renameSync(path.join(dir, '.env.agent'), path.join(cfg, 'launch-kit', '.env.agent'))
  const project = fs.mkdtempSync(path.join(os.tmpdir(), 'lk-proj-'))
  const r = await runIn(project, ['listTenants'], { XDG_CONFIG_HOME: cfg })
  assert.equal(r.code, 0, r.stderr)
  assert.equal(logins.length, 1)
  assert.ok(fs.existsSync(path.join(cfg, 'launch-kit', '.env.agent.token')))
  assert.deepEqual(fs.readdirSync(project), [])
})

test('a ./.env.agent in the working directory wins over the config dir', async () => {
  const r = await runIn(dir, ['listTenants'], { XDG_CONFIG_HOME: path.join(dir, 'nope') })
  assert.equal(r.code, 0, r.stderr)
})

test('a missing env file names the example and chmod', async () => {
  const r = await runIn(fs.mkdtempSync(path.join(os.tmpdir(), 'lk-proj-')), ['listTenants'], { XDG_CONFIG_HOME: path.join(dir, 'none') })
  assert.equal(r.code, 1)
  assert.match(r.stderr, /mkdir -p .*none\/launch-kit.*\.env\.agent\.example.*chmod 600/)
})

test('import warnings are scrubbed of injected secrets', async () => {
  respond = () => [201, JSON.stringify({ warnings: [`rejected ${SMTP_PW}`] })]
  const r = await run(['importTenant', '--json', '{"slug":"x"}', '--secret', 'smtp.smtp_password=SMTP_PASSWORD', '--confirm', '--out', path.join(dir, 'res.json')])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(leaks(r), [])
})

test('secrets with quotes or backslashes are scrubbed despite JSON escaping', async () => {
  const tricky = 'pa"ss\\x-77'
  writeAgentEnv({ SMTP_PASSWORD: tricky })
  respond = () => [201, JSON.stringify({ name: tricky, warnings: [`rejected ${tricky}`] })]
  const a = await run(['createTenant', '--json', '{"slug":"x"}', '--secret', 'name=SMTP_PASSWORD'])
  const b = await run(['importTenant', '--json', '{"slug":"x"}', '--secret', 'name=SMTP_PASSWORD', '--confirm', '--out', path.join(dir, 'r.json')])
  for (const r of [a, b]) {
    assert.equal(r.code, 0, r.stderr)
    assert.doesNotMatch(r.stdout, /pa\\?"ss/)
  }
})

test('--agent-env beats ./.env.agent, and HOME/.config is the fallback', async () => {
  const other = writeAgentEnv({})
  fs.renameSync(other, path.join(dir, 'custom.env'))
  fs.chmodSync(path.join(dir, 'custom.env'), 0o600)
  fs.writeFileSync(path.join(dir, '.env.agent'), 'LAUNCH_KIT_URL=https://wrong.invalid\n', { mode: 0o600 })
  const r = await runIn(dir, ['listTenants', '--agent-env', 'custom.env'], {})
  assert.equal(r.code, 0, r.stderr)
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'lk-home-'))
  fs.mkdirSync(path.join(home, '.config', 'launch-kit'), { recursive: true })
  fs.copyFileSync(path.join(dir, 'custom.env'), path.join(home, '.config', 'launch-kit', '.env.agent'))
  fs.chmodSync(path.join(home, '.config', 'launch-kit', '.env.agent'), 0o600)
  const project = fs.mkdtempSync(path.join(os.tmpdir(), 'lk-proj-'))
  const env = { ...process.env, HOME: home }
  delete env.XDG_CONFIG_HOME
  const h = await new Promise((resolve) => execFile('node', [CLI, 'listTenants'], { cwd: project, env }, (err, stdout, stderr) => resolve({ code: err ? err.code : 0, stderr })))
  assert.equal(h.code, 0, h.stderr)
  for (const d of [home, project]) fs.rmSync(d, { recursive: true, force: true })
})

test('symlinked env or token files are refused', async () => {
  const real = path.join(dir, 'real.env')
  fs.renameSync(path.join(dir, '.env.agent'), real)
  fs.symlinkSync(real, path.join(dir, '.env.agent'))
  const r = await run(['listTenants'])
  assert.match(r.stderr, /symlink/)
  fs.rmSync(path.join(dir, '.env.agent'))
  fs.renameSync(real, path.join(dir, '.env.agent'))
  fs.symlinkSync(path.join(dir, 'victim'), path.join(dir, '.env.agent.token'))
  const t = await run(['listTenants'])
  assert.match(t.stderr, /symlink/)
  assert.ok(!fs.existsSync(path.join(dir, 'victim')))
})

test('client id and secret in .env.agent take client_credentials, not the password', async () => {
  writeAgentEnv({ LAUNCH_KIT_CLIENT_ID: 'tool-client', LAUNCH_KIT_CLIENT_SECRET: SECRET, LAUNCH_KIT_ADMIN_EMAIL: '', LAUNCH_KIT_ADMIN_PASSWORD: '' })
  respond = () => [200, '[]']
  const r = await run(['listTenants'])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(logins.map((l) => [l.grant, l.id]), [['client_credentials', 'tool-client']])
  assert.ok(!logins[0].body.includes(SECRET), 'secret only in the Basic header')
  assert.equal(requests[0].auth, `Bearer ${TOKEN}`)
  assert.deepEqual(leaks(r), [])
})

test('the client token cache is not reused after switching to the password', async () => {
  writeAgentEnv({ LAUNCH_KIT_CLIENT_ID: 'tool-client', LAUNCH_KIT_CLIENT_SECRET: SECRET })
  await run(['listTenants'])
  writeAgentEnv({})
  await run(['listTenants'])
  assert.deepEqual(logins.map((l) => l.grant ?? 'password'), ['client_credentials', 'password'])
})

test('a wrong client secret names the status but never the secret', async () => {
  writeAgentEnv({ LAUNCH_KIT_CLIENT_ID: 'tool-client', LAUNCH_KIT_CLIENT_SECRET: 'nope' })
  const r = await run(['listTenants'])
  assert.notEqual(r.code, 0)
  assert.match(r.stderr, /status 401/)
  assert.ok(!r.stderr.includes('nope'))
})

test('a client id without a secret falls back to the password', async () => {
  writeAgentEnv({ LAUNCH_KIT_CLIENT_ID: 'tool-client' })
  const r = await run(['listTenants'])
  assert.equal(r.code, 0, r.stderr)
  assert.deepEqual(logins, [{ email: 'admin@example.com', password: PASSWORD }])
})

test('without a client or the admin password the tool says what is missing', async () => {
  writeAgentEnv({ LAUNCH_KIT_ADMIN_PASSWORD: '' })
  const r = await run(['listTenants'])
  assert.notEqual(r.code, 0)
  assert.match(r.stderr, /LAUNCH_KIT_CLIENT_ID and LAUNCH_KIT_CLIENT_SECRET, or LAUNCH_KIT_ADMIN_EMAIL and LAUNCH_KIT_ADMIN_PASSWORD/)
  assert.equal(logins.length, 0)
})

test('--secret-out into a missing folder fails before any request', async () => {
  const r = await run(['createClient', '--param', 'slug=acme', '--json', '{"name":"a"}', '--secret-out', path.join(dir, 'missing', 'c')])
  assert.notEqual(r.code, 0)
  assert.match(r.stderr, /does not exist/)
  assert.equal(logins.length + requests.length, 0)
})
