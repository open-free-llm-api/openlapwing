import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = path.dirname(fileURLToPath(import.meta.url))
const webLocaleDir = path.resolve(scriptDir, '../src/i18n/locales')
const desktopLocalePath = path.resolve(scriptDir, '../../cmd/desktop/locales.json')

function flatten(value, prefix = '', out = new Map()) {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    for (const [k, v] of Object.entries(value)) {
      flatten(v, prefix ? `${prefix}.${k}` : k, out)
    }
  } else {
    out.set(prefix, value)
  }
  return out
}

function extractMustachePlaceholders(str) {
  if (typeof str !== 'string') return []
  return [...str.matchAll(/\{\{\s*(\w+)\s*\}\}/g)].map((m) => m[1]).sort()
}

function extractPrintfVerbs(str) {
  if (typeof str !== 'string') return []
  return [...str.matchAll(/%[sdvq]/g)].map((m) => m[0])
}

const errors = []

const requiredLocales = ['en', 'zh', 'zh-TW', 'ru', 'fr', 'pt', 'es', 'ja', 'tr', 'de', 'nl', 'id', 'fi']

// 1. Validate web/src/i18n/locales/*.json against en.json
const files = (await readdir(webLocaleDir)).filter((f) => f.endsWith('.json')).sort()
for (const lang of requiredLocales) {
  if (!files.includes(`${lang}.json`)) {
    errors.push(`web locales: missing required locale "${lang}.json"`)
  }
}
if (!files.includes('en.json')) {
  errors.push('web locales: missing baseline en.json')
} else {
  const baseline = flatten(JSON.parse(await readFile(path.join(webLocaleDir, 'en.json'), 'utf8')))
  for (const file of files) {
    if (file === 'en.json') continue
    const entries = flatten(JSON.parse(await readFile(path.join(webLocaleDir, file), 'utf8')))
    for (const [key, baseVal] of baseline) {
      if (!entries.has(key)) {
        errors.push(`${file}: missing key "${key}"`)
        continue
      }
      const val = entries.get(key)
      if (typeof val !== typeof baseVal) {
        errors.push(`${file}:${key}: type mismatch (${typeof val} vs ${typeof baseVal})`)
        continue
      }
      const basePh = extractMustachePlaceholders(baseVal).join(',')
      const gotPh = extractMustachePlaceholders(val).join(',')
      if (basePh !== gotPh) {
        errors.push(`${file}:${key}: placeholder mismatch ({${gotPh}} vs {${basePh}})`)
      }
    }
    for (const key of entries.keys()) {
      if (!baseline.has(key)) {
        errors.push(`${file}: extra key "${key}"`)
      }
    }
  }
}

// 2. Validate cmd/desktop/locales.json
const desktopLocales = JSON.parse(await readFile(desktopLocalePath, 'utf8'))
for (const lang of requiredLocales) {
  if (!desktopLocales[lang]) {
    errors.push(`cmd/desktop/locales.json: missing required section "${lang}"`)
  }
}
if (desktopLocales.en) {
  const enDesk = flatten(desktopLocales.en)
  for (const [lang, section] of Object.entries(desktopLocales)) {
    if (lang === 'en') continue
    const desk = flatten(section)
    for (const [key, baseVal] of enDesk) {
      if (!desk.has(key)) {
        errors.push(`cmd/desktop/locales.json (${lang}): missing key "${key}"`)
        continue
      }
      const val = desk.get(key)
      if (typeof val !== typeof baseVal) {
        errors.push(`cmd/desktop/locales.json (${lang}):${key}: type mismatch (${typeof val} vs ${typeof baseVal})`)
        continue
      }
      const baseVerbs = extractPrintfVerbs(baseVal).join(',')
      const gotVerbs = extractPrintfVerbs(val).join(',')
      if (baseVerbs !== gotVerbs) {
        errors.push(`cmd/desktop/locales.json (${lang}):${key}: printf verb mismatch (${gotVerbs} vs ${baseVerbs})`)
      }
    }
    for (const key of desk.keys()) {
      if (!enDesk.has(key)) {
        errors.push(`cmd/desktop/locales.json (${lang}): extra key "${key}"`)
      }
    }
  }
}

if (errors.length > 0) {
  console.error(`i18n check failed with ${errors.length} issue(s):`)
  for (const err of errors) {
    console.error(`  - ${err}`)
  }
  process.exit(1)
}

console.log(`i18n check passed (${files.length} web locales + ${Object.keys(desktopLocales).length} desktop locales).`)
