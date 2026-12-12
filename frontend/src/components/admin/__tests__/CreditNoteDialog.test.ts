import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import CreditNoteDialog from '@/components/admin/CreditNoteDialog.vue'

// The credit note dialog (BRY-749): one line is chosen for the treasurer,
// each amount is limited to what is left of its line, a reason is needed,
// and the request carries the lines, the reason and the email choice.
// vue-i18n is mocked, so texts are their keys. Synthetic data only.

const client = { GET: vi.fn() }
const totpAwareFetch = vi.fn()

vi.mock('@/lib/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/apiClient')>()
  return { ...actual, useApiClient: () => client }
})
vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp: vi.fn(async () => true), totpAwareFetch }),
}))

const ok = <T>(data: T) => ({ data, response: { ok: true, status: 200, statusText: 'OK' } })

const creditable = (over: Record<string, unknown> = {}) => ({
  invoice_id: 'inv-1',
  invoice_number: 212,
  total: 3750,
  credited: 0,
  remaining: 3750,
  amount_due: 3750,
  paid: true,
  lines: [
    { line_id: 'line-1', description: 'Plassleie', sub_description: '', amount: 3750, credited: 0, remaining: 3750 },
  ],
  ...over,
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function mountDialog() {
  return mountWithPlugins(CreditNoteDialog, {
    props: { open: true, invoiceId: 'inv-1', invoiceNumber: 212 },
    attachTo: document.body,
  })
}

describe('CreditNoteDialog', () => {
  beforeEach(() => {
    client.GET.mockReset()
    totpAwareFetch.mockReset()
    document.body.innerHTML = ''
  })

  it('issues a credit note for part of a line with the reason', async () => {
    client.GET.mockResolvedValue(ok(creditable()))
    totpAwareFetch.mockResolvedValue(
      jsonResponse({ credit_note_id: 'cn-1', credit_note_number: 301, invoice_number: 212, amount: 750, applied_to_invoice: 0, credit_owed: 750, emailed: true }, 201),
    )
    const w = mountDialog()
    await flushPromises()

    expect(document.body.textContent).toContain('admin.creditNote.outcomePaid')
    const amount = document.body.querySelector<HTMLInputElement>('[data-testid="credit-note-amount"]')!
    amount.value = '750'
    amount.dispatchEvent(new Event('input'))
    const reason = document.body.querySelector<HTMLTextAreaElement>('[data-testid="credit-note-reason"]')!
    reason.value = 'Feil pris'
    reason.dispatchEvent(new Event('input'))
    await flushPromises()
    document.body.querySelector<HTMLFormElement>('[data-testid="credit-note-dialog"] form')!
      .dispatchEvent(new Event('submit'))
    await flushPromises()

    expect(totpAwareFetch).toHaveBeenCalledTimes(1)
    const [url, init] = totpAwareFetch.mock.calls[0]
    expect(url).toBe('/api/v1/admin/financials/invoices/inv-1/credit-note')
    expect(JSON.parse(init.body)).toEqual({
      lines: [{ line_id: 'line-1', amount: 750 }],
      reason: 'Feil pris',
      send_email: true,
    })
    expect(w.emitted('issued')?.[0]?.[0]).toMatchObject({ credit_note_number: 301 })
    w.unmount()
  })

  it('refuses more than is left of the line before asking the server', async () => {
    client.GET.mockResolvedValue(ok(creditable({
      credited: 3000,
      remaining: 750,
      lines: [{ line_id: 'line-1', description: 'Plassleie', sub_description: '', amount: 3750, credited: 3000, remaining: 750 }],
    })))
    const w = mountDialog()
    await flushPromises()
    const amount = document.body.querySelector<HTMLInputElement>('[data-testid="credit-note-amount"]')!
    amount.value = '751'
    amount.dispatchEvent(new Event('input'))
    const reason = document.body.querySelector<HTMLTextAreaElement>('[data-testid="credit-note-reason"]')!
    reason.value = 'Feil pris'
    reason.dispatchEvent(new Event('input'))
    await flushPromises()
    document.body.querySelector<HTMLFormElement>('[data-testid="credit-note-dialog"] form')!
      .dispatchEvent(new Event('submit'))
    await flushPromises()

    expect(totpAwareFetch).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('admin.creditNote.errors.amountTooHigh')
    w.unmount()
  })

  it('says why a faktura cannot be credited', async () => {
    client.GET.mockResolvedValue(ok(creditable({ refusal_code: 'nothing_left', refusal: 'credited in full', remaining: 0 })))
    const w = mountDialog()
    await flushPromises()
    expect(document.body.querySelector('[data-testid="credit-note-refusal"]')?.textContent).toContain(
      'admin.creditNote.errors.nothing_left',
    )
    expect(document.body.querySelector('[data-testid="credit-note-submit"]')).toBeNull()
    w.unmount()
  })
})
