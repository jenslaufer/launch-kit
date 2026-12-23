// The skills hand shell commands to agents, who run them literally. A copy of
// an example over a filled env file destroys keys that exist nowhere else.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const root = new URL('../', import.meta.url)
const files = fs.readdirSync(new URL('skills/', root)).map((name) => `skills/${name}/SKILL.md`)

/** Copies of an example that no `test -e <same target> ||` guards. */
function unguardedCopies(line) {
  return [...line.matchAll(/\bcp [^&|;`]*\.example["']? ([^&|;`\s]+)/g)]
    .filter((m) => !line.slice(0, m.index).endsWith(`test -e ${m[1]} || `))
    .map((m) => m[0])
}

test('unguardedCopies() accepts only a guard on the same target', () => {
  assert.deepEqual(unguardedCopies('test -e .env || cp .env.example .env'), [])
  for (const line of [
    'cp .env.example .env && chmod 600 .env',
    'cp -f .env.example .env',
    'cp "$x/.env.example" .env',
    'test -e other || cp .env.example .env',
    'test -e .env && cp .env.example .env',
  ]) assert.equal(unguardedCopies(line).length, 1, line)
})

test('skills never copy an env example over an existing file', () => {
  const found = files.flatMap((file) =>
    fs.readFileSync(new URL(file, root), 'utf8').split('\n')
      .flatMap((line, i) => unguardedCopies(line).map((c) => `${file}:${i + 1}: ${c}`)))
  assert.deepEqual(found, [])
})
