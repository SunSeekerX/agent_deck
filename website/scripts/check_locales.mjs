import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { fileURLToPath, pathToFileURL } from 'node:url'
import path from 'node:path'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const locales = ['zh-Hans', 'en', 'zh-Hant', 'ja', 'ko', 'de', 'fr', 'es', 'pt-BR', 'ru', 'it', 'pl', 'vi', 'id', 'tr', 'ar']
const load = async (locale) => JSON.parse(await readFile(path.join(root, 'src/data/locale_details', `${locale}.json`), 'utf8'))
const leaves = (value, prefix = '') => Object.entries(value).flatMap(([key, child]) => {
  const name = prefix ? `${prefix}.${key}` : key
  return typeof child === 'string' ? [[name, child]] : leaves(child, name)
})

const moduleCache = new Map()
const loadDataModule = (file) => {
  if (!moduleCache.has(file)) {
    moduleCache.set(file, import(pathToFileURL(path.join(root, 'src/data', file)).href))
  }
  return moduleCache.get(file)
}

const idsFrom = async (file, variable, field) => {
  const mod = await loadDataModule(file)
  const value = mod[variable]
  assert(Array.isArray(value), `${variable} must be a data array`)
  const ids = value.map((item) => {
    assert(item && typeof item === 'object', `${variable} entry must be an object`)
    const id = item[field]
    assert(typeof id === 'string' && id.trim().length > 0, `${variable}.${field} must be a stable string`)
    return id
  })
  return ids.sort()
}

const ids = Object.fromEntries(await Promise.all([
  ['agents', 'agents_catalog.ts', 'SUPPORTED_AGENTS', 'id'],
  ['storage', 'architecture_data.ts', 'STORAGE_LAYERS', 'id'],
  ['protocols', 'architecture_data.ts', 'OFFICIAL_PROTOCOLS', 'id'],
  ['architecture', 'architecture_data.ts', 'CONCENTRIC_LAYERS', 'code'],
  ['themes', 'theme_presets.ts', 'THEME_PRESETS', 'id'],
  ['cli', 'release_info.ts', 'CLI_QUICK_COMMANDS', 'id'],
].map(async ([section, ...args]) => [section, await idsFrom(...args)])))

const english = await load('en')
const englishLeaves = leaves(english)
const expectedKeys = englishLeaves.map(([key]) => key).sort()
for (const locale of locales) {
  const catalog = await load(locale)
  const entries = leaves(catalog)
  assert.deepEqual(entries.map(([key]) => key).sort(), expectedKeys, `${locale}: incomplete text fields`)
  for (const [section, expectedIds] of Object.entries(ids)) {
    assert.deepEqual(Object.keys(catalog[section]).sort(), expectedIds, `${locale}: ${section} differs from actual product data`)
  }
  for (const [key, text] of entries) {
    assert(text.trim(), `${locale}: empty ${key}`)
    if (!['zh-Hans', 'zh-Hant', 'ja'].includes(locale)) {
      assert(!/[\u3400-\u9fff]/u.test(text), `${locale}: untranslated CJK text at ${key}`)
    }
  }
  if (locale !== 'en') {
    const translated = Object.fromEntries(entries)
    for (const [key, text] of englishLeaves) {
      // Package identifiers and product theme names can be identical across languages.
      if (key.includes('.packages.') || key.startsWith('themes.') || text.split(/\s+/u).length < 5) continue
      assert.notEqual(translated[key], text, `${locale}: English prose reused at ${key}`)
    }
  }
}
console.log(`Locale integrity passed: ${locales.length} languages, ${expectedKeys.length} fields each; product IDs and prose checked.`)
