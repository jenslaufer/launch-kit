// The skills hand shell commands to agents, who run them literally. A copy of
// an example over a filled env file destroys keys that exist nowhere else.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const root = new URL('../', import.meta.url)
const files = fs.readdirSync(new URL('skills/', root)).map((name) => `skills/${name}/SKILL.md`)

test('skills never copy an env example over an existing file', () => {
  const found = []
  for (const file of files) {
    for (const [i, line] of fs.readFileSync(new URL(file, root), 'utf8').split('\n').entries()) {
      for (const m of line.matchAll(/cp [^&|;`]*\.example [^&|;`\s]+/g)) {
        if (!/test -e \S+ \|\| $/.test(line.slice(0, m.index))) found.push(`${file}:${i + 1}: ${m[0]}`)
      }
    }
  }
  assert.deepEqual(found, [])
})
