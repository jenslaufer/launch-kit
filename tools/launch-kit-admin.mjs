#!/usr/bin/env node
// Admin client for a Launch Kit instance. Commands equal OpenAPI operationIds in backend/openapi.yaml.
// Usage: node tools/launch-kit-admin.mjs <operationId> [--param k=v]... [--json '<body>' | --json-file FILE] [--secret path=KEY]...
//        [--secret-out FILE] [--out FILE] [--confirm] [--agent-env FILE]
// --agent-env defaults to ./.env.agent if it exists (a clone of the repo), else to
// ${XDG_CONFIG_HOME:-~/.config}/launch-kit/.env.agent, outside any project (plugin installs).
// Authenticates from .env.agent: with LAUNCH_KIT_CLIENT_ID and LAUNCH_KIT_CLIENT_SECRET (a platform-tenant client
// with platform:admin) through client_credentials, else as the platform admin (POST /t/<LAUNCH_KIT_TENANT>/auth/login,
// no client_id). Caches the one-hour token in <agent-env>.token (mode 600). Calls LAUNCH_KIT_URL only.
// Never prints tokens, passwords or client secrets: they are redacted, written to --secret-out, or read via --secret.
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { parseArgs } from 'node:util'
import { fileURLToPath } from 'node:url'

const ADMIN_PATH = /^\/(t\/\{slug\}\/(auth|marketing)\/admin\/|platform\/admin\/)/
const EXTRA = new Set(['createClient', 'fireEvent'])
// Test-only debug routes stay out, except reading captured mails (MAILER_MODE=capture, local tests).
const EXCLUDED = new Set(['clearCapturedMails', 'flowTick'])

// operationId -> [METHOD, path template], read from the spec so commands cannot drift.
function loadOperations() {
  const ops = {}
  let p, method, inPaths = false
  for (const line of fs.readFileSync(new URL('../backend/openapi.yaml', import.meta.url), 'utf8').split('\n')) {
    if (/^\S/.test(line)) inPaths = line.startsWith('paths:')
    if (!inPaths) continue
    const np = line.match(/^ {2}(\/\S*):\s*$/)?.[1]
    if (np) [p, method] = [np, undefined]
    method = line.match(/^ {4}(get|post|put|patch|delete):\s*(&\w+)?\s*$/)?.[1] ?? method
    const id = line.match(/^ {6}operationId:\s*(\w+)/)?.[1]
    if (id && method && (ADMIN_PATH.test(p) || EXTRA.has(id)) && !EXCLUDED.has(id)) ops[id] = [method.toUpperCase(), p]
  }
  return ops
}
export const OPERATIONS = loadOperations()

// Deletes, sends, secret rotation, changes that can lock people out or overwrite a tenant,
// and createSuppression, which stops mail to an address from every tenant.
const CONFIRM = new Set(['sendCampaign', 'activateFlow', 'rotateClientSecret', 'updateTenant', 'updateUser', 'updateClient',
  'importTenant', 'importTenantBatch', 'importContacts', 'createSuppression', 'setClientCapabilities'])
export const needsConfirm = (op) => CONFIRM.has(op) || op.startsWith('delete') || op === 'removeSegmentContact'

// Replaces every occurrence of the given values in all strings of v. Runs before
// JSON.stringify, so escaping cannot hide a value from the match.
export function scrub(v, values) {
  if (typeof v === 'string') return values.filter(Boolean).reduce((a, h) => a.split(h).join('[redacted]'), v)
  if (Array.isArray(v)) return v.map((x) => scrub(x, values))
  if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, scrub(x, values)]))
  return v
}

const SECRET_KEY = /secret|password|token/i
export function redact(v) {
  if (Array.isArray(v)) return v.map(redact)
  if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, SECRET_KEY.test(k) && typeof x === 'string' ? '[redacted]' : redact(x)]))
  return v
}

function readEnvFile(file) {
  const st = fs.lstatSync(file, { throwIfNoEntry: false })
  if (st?.isSymbolicLink()) throw new Error(`${file} is a symlink: use a regular file`)
  if (!st) throw new Error(`${path.resolve(file)} not found: mkdir -p ${path.dirname(path.resolve(file))}, copy .env.agent.example (repo or plugin root) there as ${path.basename(file)}, chmod 600 it`)
  if (st.mode & 0o077) throw new Error(`${file} is readable by others: chmod 600 ${file}`)
  const env = {}
  for (const line of fs.readFileSync(file, 'utf8').split('\n')) {
    const m = line.match(/^([A-Z0-9_]+)=(.*)$/)
    if (m) env[m[1]] = m[2].replace(/^(['"])(.*)\1$/, '$2')
  }
  return env
}

function writePrivate(file, data) {
  if (fs.lstatSync(file, { throwIfNoEntry: false })?.isSymbolicLink()) throw new Error(`${file} is a symlink: refusing to write`)
  if (fs.existsSync(file)) fs.chmodSync(file, 0o600)
  fs.writeFileSync(file, data, { mode: 0o600 })
}

// The identity the token belongs to: the client when one is configured, else the admin email.
const useClient = (env) => Boolean(env.LAUNCH_KIT_CLIENT_ID && env.LAUNCH_KIT_CLIENT_SECRET)
const identity = (env) => (useClient(env) ? `client:${env.LAUNCH_KIT_CLIENT_ID}` : env.LAUNCH_KIT_ADMIN_EMAIL)

async function login(env) {
  const auth = `${env.LAUNCH_KIT_URL}/t/${encodeURIComponent(env.LAUNCH_KIT_TENANT || 'default')}/auth`
  const res = useClient(env)
    ? await fetch(`${auth}/token`, {
      method: 'POST', redirect: 'error',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        authorization: `Basic ${Buffer.from(`${encodeURIComponent(env.LAUNCH_KIT_CLIENT_ID)}:${encodeURIComponent(env.LAUNCH_KIT_CLIENT_SECRET)}`).toString('base64')}`,
      },
      body: 'grant_type=client_credentials',
    })
    : await fetch(`${auth}/login`, {
      method: 'POST', headers: { 'content-type': 'application/json' }, redirect: 'error',
      body: JSON.stringify({ email: env.LAUNCH_KIT_ADMIN_EMAIL, password: env.LAUNCH_KIT_ADMIN_PASSWORD }),
    })
  if (!res.ok) throw new Error(`login failed: status ${res.status}${await errorFields(res, [env.LAUNCH_KIT_ADMIN_PASSWORD, env.LAUNCH_KIT_CLIENT_SECRET])}`)
  const { access_token: token, expires_in: ttl = 3600 } = await res.json()
  return { token, exp: Date.now() + ttl * 1000 }
}

async function errorFields(res, hide) {
  let p = {}
  try { p = JSON.parse(await res.text()) } catch { /* not JSON */ }
  const clean = (s) => hide.filter(Boolean).reduce((a, h) => a.split(h).join('[redacted]'), s)
  return ['error', 'error_description'].map((k) => (typeof p[k] === 'string' && p[k] ? ` ${clean(p[k])}` : '')).join('')
}

// Sets obj.a.0.b = value; a missing level becomes an array before a numeric key, else an object.
export function setPath(obj, dotted, value) {
  const keys = dotted.split('.')
  let o = obj
  keys.slice(0, -1).forEach((k, i) => { o = o[k] ??= /^\d+$/.test(keys[i + 1]) ? [] : {} })
  o[keys.at(-1)] = value
}

async function main() {
  const { positionals, values: v } = parseArgs({
    allowPositionals: true,
    options: {
      'agent-env': { type: 'string' }, json: { type: 'string' }, 'json-file': { type: 'string' },
      param: { type: 'string', multiple: true, default: [] }, secret: { type: 'string', multiple: true, default: [] },
      'secret-out': { type: 'string' }, out: { type: 'string' }, confirm: { type: 'boolean', default: false },
    },
  })
  const [op] = positionals
  if (!op) throw new Error('usage: launch-kit-admin.mjs <operationId> [--param k=v] [--json body | --json-file FILE] [--secret path=KEY] [--secret-out FILE] [--out FILE] [--confirm]')
  const entry = OPERATIONS[op]
  if (!entry) throw new Error(`unknown operation: ${op} (see the operationIds under /admin/ in backend/openapi.yaml)`)
  if (needsConfirm(op) && !v.confirm) throw new Error(`${op} changes or deletes data: ask the human, then rerun with --confirm`)

  const params = Object.fromEntries(v.param.map((p) => {
    const i = p.indexOf('=')
    if (i < 1) throw new Error(`bad --param ${p}, want k=v`)
    return [p.slice(0, i), p.slice(i + 1)]
  }))
  const urlPath = entry[1].replace(/\{(\w+)\}/g, (_, name) => {
    if (params[name] === undefined) throw new Error(`${op}: missing path param ${name} (--param ${name}=...)`)
    if (/^\.{1,2}$/.test(params[name])) throw new Error(`${op}: bad path param ${name}`)
    const val = encodeURIComponent(params[name])
    delete params[name]
    return val
  })
  if (v.json !== undefined && v['json-file']) throw new Error('pass --json or --json-file, not both')
  const raw = v['json-file'] ? fs.readFileSync(v['json-file'], 'utf8') : v.json
  let body
  if (raw !== undefined) {
    try { body = JSON.parse(raw) } catch { throw new Error('invalid --json') } // never echo the input
  }
  const issuesSecret = op === 'rotateClientSecret' || (op === 'createClient' && body?.public !== true) ||
    (op === 'updateClient' && body?.public === false)
  if (issuesSecret && !v['secret-out']) throw new Error(`${op} returns a client secret shown only once: pass --secret-out FILE`)
  // Checked before the request: a secret shown once must not be lost to a missing folder.
  if (v['secret-out'] && !fs.existsSync(path.dirname(path.resolve(v['secret-out'])))) {
    throw new Error(`--secret-out: folder ${path.dirname(path.resolve(v['secret-out']))} does not exist, create it first`)
  }
  if (op === 'exportTenant' && !v.out) throw new Error('exportTenant returns users and sealed secrets: pass --out FILE')

  const envFile = v['agent-env'] ?? (fs.existsSync('.env.agent') ? '.env.agent'
    : path.join(process.env.XDG_CONFIG_HOME || path.join(os.homedir(), '.config'), 'launch-kit', '.env.agent'))
  const env = readEnvFile(envFile)
  if (!env.LAUNCH_KIT_URL) throw new Error(`missing in ${envFile}: LAUNCH_KIT_URL`)
  if (!useClient(env) && !(env.LAUNCH_KIT_ADMIN_EMAIL && env.LAUNCH_KIT_ADMIN_PASSWORD)) {
    throw new Error(`missing in ${envFile}: LAUNCH_KIT_CLIENT_ID and LAUNCH_KIT_CLIENT_SECRET, or LAUNCH_KIT_ADMIN_EMAIL and LAUNCH_KIT_ADMIN_PASSWORD`)
  }
  env.LAUNCH_KIT_URL = env.LAUNCH_KIT_URL.replace(/\/$/, '')
  const url = new URL(env.LAUNCH_KIT_URL)
  if (url.protocol !== 'https:' && !['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)) {
    throw new Error('LAUNCH_KIT_URL must use https (http only for localhost)')
  }
  const injected = []
  for (const s of v.secret) {
    const [dotted, key] = s.split('=')
    if (!dotted || !key) throw new Error(`bad --secret ${s}, want path=KEY`)
    if (key.startsWith('LAUNCH_KIT_')) throw new Error(`--secret cannot inject ${key}`)
    if (!env[key]) throw new Error(`${key} is not set in ${envFile}`)
    setPath(body ??= {}, dotted, env[key])
    injected.push(env[key])
  }

  const cacheFile = `${envFile}.token`
  let cached
  try { cached = JSON.parse(fs.readFileSync(cacheFile, 'utf8')) } catch { /* no cache */ }
  const fresh = cached?.url === env.LAUNCH_KIT_URL && cached?.email === identity(env) && cached.exp > Date.now() + 60_000
  let { token } = fresh ? cached : {}
  const relogin = async () => {
    const t = await login(env)
    writePrivate(cacheFile, JSON.stringify({ url: env.LAUNCH_KIT_URL, email: identity(env), ...t }))
    return t.token
  }
  token ??= await relogin()

  const qs = new URLSearchParams(params).toString()
  const send = (t) => fetch(`${env.LAUNCH_KIT_URL}${urlPath}${qs ? `?${qs}` : ''}`, {
    method: entry[0], redirect: 'error',
    headers: { authorization: `Bearer ${t}`, ...(body === undefined ? {} : { 'content-type': 'application/json' }) },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  let res = await send(token)
  if (res.status === 401 && fresh) res = await send(await relogin())
  if (!res.ok) throw new Error(`${op} failed: status ${res.status}${await errorFields(res, [token, env.LAUNCH_KIT_ADMIN_PASSWORD, env.LAUNCH_KIT_CLIENT_SECRET, ...injected])}`)

  const text = await res.text()
  if (v.out) {
    writePrivate(v.out, text)
    console.log(`${op}: status ${res.status}, ${Buffer.byteLength(text)} bytes written to ${v.out}`)
    // Import results hold new client secrets; only their warnings are safe to show.
    let warnings
    try { warnings = JSON.parse(text).warnings } catch { /* not JSON */ }
    if (warnings !== undefined) console.log(JSON.stringify({ warnings: scrub(redact(warnings), injected) }, null, 2))
    return
  }
  let out = /json/.test(res.headers.get('content-type') || '') && text ? JSON.parse(text) : text
  if (v['secret-out'] && out?.client_secret) {
    writePrivate(v['secret-out'], `CLIENT_ID=${out.client_id}\nCLIENT_SECRET=${out.client_secret}\n`)
    console.error(`client secret written to ${v['secret-out']}`)
  }
  out = scrub(redact(out), injected)
  console.log(typeof out === 'string' ? out : JSON.stringify(out, null, 2))
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  main().catch((e) => { console.error(e.message); process.exit(1) })
}
