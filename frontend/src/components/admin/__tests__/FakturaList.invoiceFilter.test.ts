import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import FakturaList from '@/components/admin/FakturaList.vue'

// The member card's faktura history links to `?invoice=<number>`, which
// narrows the list to that faktura until the chip is cleared (BRY-759).

vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp: vi.fn(async () => true), totpAwareFetch: vi.fn() }),
}))

function row(id: string, invoice_number: number) {
  return {
    id,
    invoice_number,
    user_id: null,
    member_name: 'Synthetic Member',
    member_email: 'synthetic@example.test',
    total_amount: 450,
    issue_date: '2026-05-08',
    due_date: '2026-05-22',
    price_item_name: '',
    fiscal_year: 2026,
    description: '',
    created_at: '2026-05-08T00:00:00Z',
    sent_at: '2026-05-08T00:00:00Z',
    last_reminder_at: null,
    status: 'open',
    paid: false,
    online_paid_at: null,
    online_payment_opt_in: null,
    credits_invoice_number: null,
    credit_state: null,
    credited_by_invoice_number: null,
  }
}

describe('FakturaList invoice deep link', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ items: [row('a', 301), row('b', 302)], status: 'sent' }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    )))
  })
  afterEach(() => vi.unstubAllGlobals())

  it('shows only the linked faktura until the filter is cleared', async () => {
    const w = mountWithPlugins(FakturaList, {
      props: { status: 'sent' },
      initialRoute: '/?tab=sent&invoice=302',
      piniaOptions: { initialState: { auth: { user: { roles: ['treasurer'] } } } },
    })
    await flushPromises()
    expect(w.text()).toContain('302')
    expect(w.text()).not.toContain('301')

    await w.find('[data-testid="invoice-filter-chip"]').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('301')
    expect(w.find('[data-testid="invoice-filter-chip"]').exists()).toBe(false)
    const query = w.vm.$router.currentRoute.value.query
    expect(query.invoice).toBeUndefined()
    expect(query.tab).toBe('sent')
  })
})
