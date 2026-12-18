// Drift guard for the admin design system (spec, "Guard against drift"):
// every .vue file uses token utilities and i18n keys only. There is no
// escape list: a palette class or a hard-coded string fails its file.
import { describe, it, expect } from 'vitest'
import { readFileSync, globSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { resolve } from 'node:path'
import { parse } from 'vue/compiler-sfc'

const REPO = resolve(fileURLToPath(import.meta.url), '../../../..')

const PALETTE =
  /(?<![\w-])(?:bg|text|border|ring|divide|outline|fill|stroke|from|to|via|placeholder|accent|caret|decoration|shadow)(?:-[xytrblse])?-(?:(?:slate|gray|zinc|neutral|stone|blue|indigo|violet|purple|sky|teal|emerald|green|red|rose|amber|orange|yellow)-\d+|white|black)(?![\w-])/g
// AST node types of @vue/compiler-core (not re-exported by vue/compiler-sfc).
const NodeTypes = { TEXT: 2, ATTRIBUTE: 6, DIRECTIVE: 7 }
const TEXT_ATTRS = ['label', 'placeholder', 'title', 'aria-label']
const WORD = /\p{L}/u
const STRING_LITERAL = /(['"`])((?:\\.|(?!\1)[^\\])*)\1/g
const T_CALL = /(?:^|[^\w$])\$?t\(\s*(['"`])(?:\\.|(?!\1)[^\\])*\1/g

/** True when a bound expression holds a string literal with a word, outside t('key'). */
function hasLiteralWords(expression) {
  const rest = expression.replace(T_CALL, '')
  return [...rest.matchAll(STRING_LITERAL)].some(([, , body]) => WORD.test(body.replace(/\$\{[^}]*\}/g, '')))
}

function hardCodedStrings(source) {
  const template = parse(source).descriptor.template
  if (!template) return []
  const found = []
  const walk = (node) => {
    if (node.type === NodeTypes.TEXT && WORD.test(node.content)) {
      found.push(`text "${node.content.trim()}"`)
    }
    for (const prop of node.props ?? []) {
      if (prop.type === NodeTypes.ATTRIBUTE && TEXT_ATTRS.includes(prop.name) && WORD.test(prop.value?.content ?? '')) {
        found.push(`${prop.name}="${prop.value.content}"`)
      }
      if (
        prop.type === NodeTypes.DIRECTIVE && prop.name === 'bind' &&
        TEXT_ATTRS.includes(prop.arg?.content) && hasLiteralWords(prop.exp?.content ?? '')
      ) {
        found.push(`:${prop.arg.content}="${prop.exp.content}"`)
      }
    }
    for (const child of node.children ?? []) walk(child)
  }
  walk(template.ast)
  return found
}

/** Palette classes and hard-coded user-facing strings in one .vue source. */
function findViolations(source) {
  const palette = [...new Set(source.match(PALETTE) ?? [])].map((c) => `class ${c}`)
  return [...palette, ...hardCodedStrings(source)]
}

const vueFiles = globSync('frontend/src/**/*.vue', { cwd: REPO }).sort()
const tpl = (body) => `<template>${body}</template>`

describe('findViolations()', () => {
  it.each([
    'bg-slate-900', 'bg-white', 'text-black', 'hover:bg-slate-800', 'lg:text-gray-500',
    'focus:ring-blue-500', 'bg-slate-900/50', 'border-t-slate-200', 'divide-slate-100',
    'placeholder:text-slate-400', 'from-indigo-500', 'shadow-black/5', 'outline-white',
  ])('reports %s', (cls) => {
    const bare = cls.replace(/^[\w-]+:/, '').replace(/\/\d+$/, '')
    expect(findViolations(tpl(`<div class="${cls}" />`))).toEqual([`class ${bare}`])
  })

  it('reports palette classes in script blocks', () => {
    const src = `<script setup>const c = { danger: 'bg-red-600 text-white' }</script>${tpl('<div :class="c" />')}`
    expect(findViolations(src)).toEqual(['class bg-red-600', 'class text-white'])
  })

  it.each([
    'bg-surface', 'text-muted', 'border-border-strong', 'bg-primary', 'text-on-primary',
    'hover:bg-surface-subtle', 'ring-ring', 'text-sm', 'border-2', 'shadow-overlay',
    'rounded-(--radius)', 'whitespace-nowrap', 'my-text-white', 'bg-white-ish',
  ])('accepts %s', (cls) => {
    expect(findViolations(tpl(`<div class="${cls}" />`))).toEqual([])
  })

  it('reports template text with words', () => {
    expect(findViolations(tpl('<button>Save</button>'))).toEqual(['text "Save"'])
  })

  it('reports text inside v-if branches', () => {
    expect(findViolations(tpl('<p v-if="a">Lädt</p><p v-else>{{ x }}</p>'))).toEqual(['text "Lädt"'])
  })

  it.each([
    ['label', '<BaseInput label="Email" />', 'label="Email"'],
    ['placeholder', '<input placeholder="admin@example.com" />', 'placeholder="admin@example.com"'],
    ['title', '<span title="Copy" />', 'title="Copy"'],
    ['aria-label', '<button aria-label="Close" />', 'aria-label="Close"'],
    ['bound literal', `<span :title="x ? 'Differs' : undefined" />`, `:title="x ? 'Differs' : undefined"`],
  ])('reports a hard-coded %s', (_, body, expected) => {
    expect(findViolations(tpl(body))).toEqual([expected])
  })

  it.each([
    '<button>{{ $t(\'common.save\') }}</button>',
    '<BaseInput :label="t(\'contacts.email\')" />',
    `<span :title="x ? t('a.b') : undefined" />`,
    '<input placeholder="••••••••" />',
    '<span title="—" />',
    '<span :title="`${name}`" />',
    '<span :aria-label="name" />',
    '<div class="flex">{{ count }} · {{ total }}</div>',
    '<!-- a comment with words -->',
    '<input type="email" name="email" />',
  ])('accepts %s', (body) => {
    expect(findViolations(tpl(body))).toEqual([])
  })

  it('accepts a file without a template', () => {
    expect(findViolations('<script setup>const a = 1</script>')).toEqual([])
  })
})

describe('scope', () => {
  it('finds the .vue files under frontend/src', () => {
    expect(vueFiles).toContain('frontend/src/App.vue')
    expect(vueFiles).toContain('frontend/src/views/StyleguideView.vue')
  })

  it('holds no escape list beside it', () => {
    expect(globSync('designGuard.allowlist*', { cwd: resolve(fileURLToPath(import.meta.url), '..') })).toEqual([])
  })
})

describe('design guard', () => {
  it.each(vueFiles)('%s', (file) => {
    const violations = findViolations(readFileSync(`${REPO}/${file}`, 'utf8'))
    expect(violations, `${file} uses palette classes or hard-coded strings`).toEqual([])
  })
})
