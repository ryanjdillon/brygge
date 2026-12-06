import { describe, it, expect } from 'vitest'
import de from '@/locales/de.json'
import en from '@/locales/en.json'
import fr from '@/locales/fr.json'
import it_ from '@/locales/it.json'
import nb from '@/locales/nb.json'
import nl from '@/locales/nl.json'
import nn from '@/locales/nn.json'
import pl from '@/locales/pl.json'
import { SUPPLIER_INVOICE_ERROR_CODES } from '@/composables/useSupplierInvoices'

// The Inngående fakturaer tab (BRY-730, BRY-731) in every locale: English
// is the reference; the rest must have every key and the same
// {placeholders}, and every refusal code is worded.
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

type Messages = { admin: { supplierInvoices: unknown; bankImports: { tabSupplierInvoices: string } } }
const pick = (messages: unknown): Record<string, string> => ({
  ...flatten((messages as Messages).admin.supplierInvoices, 'admin.supplierInvoices'),
  'admin.bankImports.tabSupplierInvoices': (messages as Messages).admin.bankImports.tabSupplierInvoices,
})

const reference = pick(en)

describe('supplier invoice locale keys', () => {
  it('words every refusal code', () => {
    for (const code of [...SUPPLIER_INVOICE_ERROR_CODES, 'generic']) {
      expect(reference[`admin.supplierInvoices.errors.${code}`], code).toBeTruthy()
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
})
