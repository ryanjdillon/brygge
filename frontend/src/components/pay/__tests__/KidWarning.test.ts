import { describe, it, expect } from 'vitest'
import { mountWithPlugins } from '@/test/test-utils'
import KidWarning from '@/components/pay/KidWarning.vue'
import InvoiceList from '@/components/portal/InvoiceList.vue'
import type { MemberInvoice } from '@/composables/useMyInvoices'

// The KID fallback (BRY-689): pay with 'Faktura NN' when a bank rejects the KID.
describe('KidWarning', () => {
  it('names the faktura when it has a number', () => {
    const w = mountWithPlugins(KidWarning, { props: { invoiceNumber: 302 } })
    expect(w.text()).toContain('pay.kidWarningTitle')
    expect(w.text()).toContain('pay.kidWarningText')
    expect(w.text()).not.toContain('pay.kidWarningTextGeneric')
  })

  it('explains the pattern without a number', () => {
    const w = mountWithPlugins(KidWarning)
    expect(w.text()).toContain('pay.kidWarningTextGeneric')
  })
})

function invoice(overrides: Partial<MemberInvoice> = {}): MemberInvoice {
  return {
    id: 'inv-1',
    invoice_number: 70,
    kid_number: '1234567890',
    total_amount: 1500,
    issue_date: '2026-01-01',
    due_date: '2999-01-01',
    sent_at: '2026-01-01T00:00:00Z',
    paid: false,
    payment_received: false,
    credit_note: false,
    credited: false,
    owed: true,
    price_item_name: 'Havneplass',
    description: 'Årsavgift',
    has_pdf: true,
    ...overrides,
  }
}

describe('InvoiceList KID warning', () => {
  const shown = (invoices: MemberInvoice[]) =>
    mountWithPlugins(InvoiceList, { props: { invoices } })
      .find('[data-testid="kid-warning"]')
      .exists()

  it('shows while a listed faktura is unpaid or overdue with a KID', () => {
    expect(shown([invoice()])).toBe(true)
    expect(shown([invoice({ due_date: '2020-01-01' })])).toBe(true)
  })

  it('names the faktura when only one is owed, and explains the pattern for several', () => {
    const one = mountWithPlugins(InvoiceList, { props: { invoices: [invoice(), invoice({ id: 'inv-2', paid: true, owed: false })] } })
    expect(one.text()).toContain('pay.kidWarningText')
    expect(one.text()).not.toContain('pay.kidWarningTextGeneric')
    const two = mountWithPlugins(InvoiceList, { props: { invoices: [invoice(), invoice({ id: 'inv-2', invoice_number: 71 })] } })
    expect(two.text()).toContain('pay.kidWarningTextGeneric')
  })

  it('hides when nothing listed asks for a KID payment', () => {
    expect(shown([invoice({ paid: true, owed: false })])).toBe(false)
    expect(shown([invoice({ kid_number: '' })])).toBe(false)
    expect(
      shown([invoice({ total_amount: -1500, credit_note: true, owed: false })]),
    ).toBe(false)
    expect(shown([])).toBe(false)
  })
})
