import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import MemberFakturaHistory from '@/components/admin/MemberFakturaHistory.vue'
import { historyStatus, fakturaTab, type FakturaStatusRow } from '@/lib/fakturaStatus'

// The member card's faktura history (BRY-759). Synthetic rows only.

const TODAY = new Date('2026-06-15T12:00:00')

function row(over: Partial<FakturaStatusRow> & Record<string, unknown> = {}) {
  return {
    id: 'x',
    invoice_number: 100,
    user_id: '00000000-0000-0000-0000-000000000001',
    issue_date: '2026-05-01',
    due_date: '2026-07-01',
    total_amount: 1250,
    status: 'open',
    sent_at: '2026-05-01T08:00:00Z',
    paid: false,
    online_paid_at: null,
    credited_by_invoice_number: null,
    credit_state: null,
    amount_due: 1250,
    imported: false,
    ...over,
  }
}

describe('historyStatus', () => {
  it.each([
    ['paid by a linked payment', { paid: true }, 'paid'],
    ['paid online before settlement', { online_paid_at: '2026-05-02T10:00:00Z' }, 'paid'],
    ['covered by applied credit', { amount_due: 0 }, 'paid'],
    ['open before its due date', {}, 'open'],
    ['overdue after its due date', { due_date: '2026-06-01' }, 'overdue'],
    ['credited in full by a credit note', { credited_by_invoice_number: 101 }, 'credited'],
    ['refunded in full', { credit_state: 'refunded', paid: true }, 'credited'],
    ['a credit note', { total_amount: -300, credit_state: 'issued' }, 'credit_note'],
    ['voided', { status: 'voided' }, 'voided'],
    ['not sent', { sent_at: null }, 'draft'],
    ['imported and credited in the previous system', { imported: true, sent_at: null, status: 'voided' }, 'credited'],
    ['imported and paid in Brygge', { imported: true, sent_at: null, paid: true }, 'paid'],
    ['imported and paid online', { imported: true, sent_at: null, online_paid_at: '2026-05-02T10:00:00Z' }, 'paid'],
    ['imported and covered by applied credit', { imported: true, sent_at: null, amount_due: 0 }, 'paid'],
    ['imported and credited by a linked credit note', { imported: true, sent_at: null, credited_by_invoice_number: 13 }, 'credited'],
    ['an imported credit note', { imported: true, sent_at: null, total_amount: -200 }, 'credit_note'],
  ])('%s', (_name, over, want) => {
    expect(historyStatus(row(over), TODAY)).toBe(want)
  })

  it('gives an imported faktura with no known payment no status', () => {
    expect(historyStatus(row({ imported: true, sent_at: null, due_date: '2025-01-01' }), TODAY)).toBeNull()
  })
})

describe('fakturaTab', () => {
  it('maps each faktura to the Faktura tab that lists it', () => {
    expect(fakturaTab(row())).toBe('sent')
    expect(fakturaTab(row({ sent_at: null }))).toBe('drafts')
    expect(fakturaTab(row({ status: 'voided' }))).toBe('voided')
    expect(fakturaTab(row({ imported: true }))).toBe('imported')
  })
})

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

describe('MemberFakturaHistory', () => {
  const items = [
    row({ id: 'a', invoice_number: 205, issue_date: '2026-05-01', paid: true }),
    row({ id: 'b', invoice_number: 150, issue_date: '2026-01-10', sent_at: null }),
    row({ id: 'c', invoice_number: 12, issue_date: '2025-11-20', imported: true, sent_at: null }),
  ]
  const fetchMock = vi.fn(async () => jsonResponse({ items, status: 'all' }))

  beforeEach(() => {
    fetchMock.mockClear()
    vi.stubGlobal('fetch', fetchMock)
  })
  afterEach(() => vi.unstubAllGlobals())

  async function mountFor(userId = '00000000-0000-0000-0000-000000000001') {
    const w = mountWithPlugins(MemberFakturaHistory, { props: { userId } })
    await flushPromises()
    return w
  }

  it("asks for every faktura of that member", async () => {
    await mountFor()
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/admin/financials/invoices?status=all&user_id=00000000-0000-0000-0000-000000000001',
      { credentials: 'include' },
    )
  })

  it('lists the rows in server order with number, amount and status', async () => {
    const w = await mountFor()
    const rows = w.findAll('[data-testid="faktura-history-row"]')
    expect(rows).toHaveLength(3)
    expect(rows[0].text()).toContain('#205')
    expect(rows[0].text()).toMatch(/1\s250,00/)
    expect(rows[0].find('[data-testid="faktura-history-status"]').text()).toBe('admin.users.fakturaHistory.status.paid')
    expect(rows[1].find('[data-testid="faktura-history-status"]').text()).toBe('admin.users.fakturaHistory.status.draft')
  })

  it('scrolls inside a fixed height', async () => {
    const w = await mountFor()
    const list = w.find('[data-testid="faktura-history-list"]')
    expect(list.classes()).toContain('max-h-64')
    expect(list.classes()).toContain('overflow-y-auto')
  })

  it('marks an import, gives it no paid status and no link', async () => {
    const w = await mountFor()
    const imported = w.findAll('[data-testid="faktura-history-row"]')[2]
    expect(imported.find('[data-testid="faktura-history-imported"]').text()).toBe('admin.users.fakturaHistory.imported')
    expect(imported.find('[data-testid="faktura-history-status"]').exists()).toBe(false)
    expect(imported.find('a').exists()).toBe(false)
  })

  it('links a Brygge faktura to its Faktura tab', async () => {
    const w = await mountFor()
    const links = w.findAll('[data-testid="faktura-history-row"] a')
    expect(links).toHaveLength(2)
    expect(links[0].attributes('href')).toBe('/admin/accounting/faktura?tab=sent&invoice=205')
    expect(links[1].attributes('href')).toBe('/admin/accounting/faktura?tab=drafts&invoice=150')
  })

  it('says so when the member has no fakturas', async () => {
    fetchMock.mockImplementationOnce(async () => jsonResponse({ items: [], status: 'all' }))
    const w = await mountFor()
    expect(w.find('[data-testid="faktura-history-empty"]').exists()).toBe(true)
  })
})
