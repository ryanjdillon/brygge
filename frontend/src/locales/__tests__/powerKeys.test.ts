import { describe, it, expect } from 'vitest'
import de from '@/locales/de.json'
import en from '@/locales/en.json'
import fr from '@/locales/fr.json'
import it_ from '@/locales/it.json'
import nb from '@/locales/nb.json'
import nl from '@/locales/nl.json'
import nn from '@/locales/nn.json'
import pl from '@/locales/pl.json'
import { POWER_ERROR_CODES } from '@/composables/usePower'

// The Strøm page (BRY-721, BRY-722) is used by the harbor master and the
// treasurer in their own language. English is the reference; the rest must
// have every key and the same {placeholders}.
const LOCALES: Record<string, unknown> = { de, fr, it: it_, nb, nl, nn, pl }

function flatten(node: unknown, prefix = ''): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [k, v] of Object.entries((node ?? {}) as Record<string, unknown>)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (typeof v === 'string') out[key] = v
    else Object.assign(out, flatten(v, key))
  }
  return out
}

const placeholders = (s: string) => [...new Set([...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]))].sort()

const pick = (messages: unknown): Record<string, string> => ({
  ...flatten((messages as { power: unknown }).power, 'power'),
  'admin.sidebar.power': (messages as { admin: { sidebar: { power: string } } }).admin.sidebar.power,
})

const reference = pick(en)

describe('power locale keys', () => {
  it('words every refusal code', () => {
    for (const code of POWER_ERROR_CODES) {
      expect(reference[`power.errors.${code}`], code).toBeTruthy()
    }
  })

  for (const [locale, messages] of Object.entries(LOCALES)) {
    it(`${locale} has every key, with the placeholders of English`, () => {
      const got = pick(messages)
      expect(Object.keys(got).sort()).toEqual(Object.keys(reference).sort())
      for (const [key, text] of Object.entries(reference)) {
        expect(got[key], key).toBeTruthy()
        expect(placeholders(got[key]), key).toEqual(placeholders(text))
      }
    })
  }

  it('never says MVA on the page', () => {
    for (const messages of [en, ...Object.values(LOCALES)]) {
      for (const [key, text] of Object.entries(pick(messages))) {
        expect(/\bmva\b|\bvat\b|inkl\./i.test(text), `${key}: ${text}`).toBe(false)
      }
    }
  })
})
