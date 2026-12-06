import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import PowerBillingTab from '@/components/admin/power/PowerBillingTab.vue'

const client = { GET: vi.fn(), POST: vi.fn(), PATCH: vi.fn(), PUT: vi.fn(), DELETE: vi.fn() }
const askConfirm = vi.fn()
const ensureFreshTotp = vi.fn()

vi.mock('@/lib/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/apiClient')>()
  return { ...actual, useApiClient: () => client }
})
vi.mock('@/stores/confirm', () => ({ useConfirm: () => askConfirm }))
vi.mock('@/composables/useFreshTotp', () => ({ useFreshTotp: () => ({ ensureFreshTotp, totpAwareFetch: vi.fn() }) }))

const ok = <T>(data: T, status = 200) => ({ data, response: { ok: true, status, statusText: 'OK' } })
const refused = (status: number, code: string) => ({
  error: { error: code, code },
  response: { ok: false, status, statusText: 'Refused' },
})

const round = (extra: Record<string, unknown> = {}) => ({
  id: 'r1',
  status: 'draft',
  period_start: '2025-10-14',
  period_end: '2026-11-03',
  start_fixed: false,
  manual_cost: 0,
  manual_cost_note: '',
  bank_cost: 1000,
  bank_row_count: 1,
  purchased_kwh: 2000,
  cost_total: null,
  base_rate: null,
  markup_percent: null,
  unit_price: null,
  min_invoice_amount: null,
  billed_kwh: null,
  invoice_count: null,
  due_date: null,
  issued_at: null,
  created_at: '2026-12-01T10:00:00Z',
  ...extra,
})

const preview = {
  round: round(),
  cost_total: 1000,
  purchased_kwh: 2000,
  base_rate: 0.5,
  markup_percent: 20,
  unit_price: 0.6,
  min_invoice_amount: 50,
  members: [
    {
      user_id: 'm1',
      member_name: 'Synthetic Member',
      lines: [
        {
          usage_id: 'u1',
          outlet_label: 'B-07',
          outlet_is_placeholder: false,
          reading_date: '2025-10-14',
          kwh: 312.4,
          billed_kwh: 312,
          amount: 187.2,
          description: 'Strøm, forbruk til avlesning 14.10.2025: 312 kWh (uttak B-07)',
        },
      ],
      billed_kwh: 312,
      amount: 187.2,
      skipped: false,
    },
    { user_id: 'm2', member_name: 'Small User', lines: [], billed_kwh: 10, amount: 6, skipped: true },
  ],
  invoice_count: 1,
  billed_kwh: 312,
  total_amount: 187.2,
  skipped_count: 1,
  skipped_kwh: 10,
  missing: [] as string[],
  warnings: [] as string[],
  fingerprint: 'fp-1',
}

// Synthetic bank rows and supplier invoices (BRY-737).
let bankRows: Record<string, unknown>[] = []
let invoiceCands: Record<string, unknown>[] = []
const bankRow = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  row_date: '2026-11-20',
  amount: 400,
  counterpart: 'Kraftselskapet AS',
  description: 'Strøm',
  selected: false,
  taken_by: null,
  invoice_counted: false,
  ...extra,
})
const invoiceCand = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  supplier_name: 'Kraftselskapet AS',
  invoice_number: `9${id}`,
  invoice_date: '2026-11-04',
  period_from: '2026-10-01',
  period_to: '2026-10-31',
  amount: 400,
  kwh: 800,
  selected: false,
  taken_by: null,
  bank_row_id: null,
  bank_row_round_id: null,
  ...extra,
})

function routeGET(path: string) {
  switch (path) {
    case '/api/v1/admin/power/settings':
      return ok({ markup_percent: 20, min_invoice_amount: 50, supplier_match: 'Kraftselskap' })
    case '/api/v1/admin/power/rounds':
      return ok({ rounds: [round()] })
    case '/api/v1/admin/power/rounds/{roundID}/bank-rows':
      return ok({ bank_rows: bankRows })
    case '/api/v1/admin/power/rounds/{roundID}/supplier-invoices':
      return ok({ supplier_invoices: invoiceCands })
    case '/api/v1/admin/power/rounds/{roundID}/preview':
      return ok(preview)
  }
  throw new Error(`unexpected GET ${path}`)
}

beforeEach(() => {
  vi.clearAllMocks()
  bankRows = []
  invoiceCands = []
  client.GET.mockImplementation(async (path: string) => routeGET(path))
  ensureFreshTotp.mockResolvedValue(true)
  askConfirm.mockResolvedValue(true)
})

const asTreasurer = { initialState: { auth: { user: { roles: ['treasurer'] } } } }

async function mountTab() {
  const w = mountWithPlugins(PowerBillingTab, { piniaOptions: asTreasurer, global: { stubs: { Teleport: true } } })
  await flushPromises()
  return w
}

describe('PowerBillingTab', () => {
  it('shows the preview: price, billable members and the ones that wait', async () => {
    const w = await mountTab()
    expect(w.find('[data-testid="unit-price"]').text()).toContain('0,60')
    expect(w.findAll('[data-testid="preview-member"]')).toHaveLength(1)
    expect(w.find('[data-testid="preview-skipped"]').text()).toContain('Small User')
  })

  it('asks for the step-up before the confirm, then issues what the preview showed', async () => {
    client.POST.mockResolvedValue(ok({ round: round({ status: 'issued' }), invoices: [{ invoice_id: 'i1' }], already_issued: false }, 201))
    const w = await mountTab()
    const order: string[] = []
    ensureFreshTotp.mockImplementation(async () => (order.push('totp'), true))
    askConfirm.mockImplementation(async () => (order.push('confirm'), true))
    await w.find('[data-testid="round-issue"]').trigger('click')
    await flushPromises()
    expect(order.slice(0, 2)).toEqual(['totp', 'confirm'])
    expect(client.POST).toHaveBeenCalledWith(
      '/api/v1/admin/power/rounds/{roundID}/issue',
      expect.objectContaining({
        params: { path: { roundID: 'r1' } },
        body: expect.objectContaining({ expected_unit_price: 0.6, expected_invoice_count: 1, expected_total: 187.2, expected_fingerprint: 'fp-1' }),
      }),
    )
  })

  it('sends nothing when the step-up is cancelled', async () => {
    ensureFreshTotp.mockResolvedValue(false)
    const w = await mountTab()
    await w.find('[data-testid="round-issue"]').trigger('click')
    await flushPromises()
    expect(askConfirm).not.toHaveBeenCalled()
    expect(client.POST).not.toHaveBeenCalled()
  })

  it('words a stale preview', async () => {
    client.POST.mockResolvedValue(refused(409, 'preview_changed'))
    const w = await mountTab()
    await w.find('[data-testid="round-issue"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="draft-error"]').text()).toBe('power.errors.preview_changed')
  })

  it('saves the ticked invoices before the bank rows and leaves out the row that paid one', async () => {
    bankRows = [bankRow('b1', { selected: true }), bankRow('b2', { selected: true })]
    invoiceCands = [invoiceCand('i1', { bank_row_id: 'b1', bank_row_round_id: 'r1' })]
    client.PATCH.mockResolvedValue(ok(round()))
    client.PUT.mockResolvedValue(ok(round()))
    const w = await mountTab()
    await w.find('[data-testid="invoice-i1"]').setValue(true)
    expect(w.find('[data-testid="purchased-from-invoices"]').exists()).toBe(true)
    await w.find('[data-testid="draft-save"]').trigger('click')
    await flushPromises()
    const puts = client.PUT.mock.calls.map((c) => [c[0], c[1].body])
    expect(puts).toEqual([
      ['/api/v1/admin/power/rounds/{roundID}/supplier-invoices', { invoice_ids: ['i1'] }],
      ['/api/v1/admin/power/rounds/{roundID}/bank-rows', { bank_row_ids: ['b2'] }],
    ])
  })

  it('shows the kWh overlap warning and marks a cost-only invoice', async () => {
    preview.warnings = ['invoice_kwh_overlap']
    invoiceCands = [invoiceCand('i3', { kwh: null })]
    try {
      const w = await mountTab()
      expect(w.find('[data-testid="preview-warning-invoice_kwh_overlap"]').exists()).toBe(true)
      expect(w.find('[data-testid="invoice-candidates"]').text()).toContain('power.billing.costOnly')
    } finally {
      preview.warnings = []
    }
  })

  it('blocks an invoice whose bank payment counts in another round', async () => {
    invoiceCands = [invoiceCand('i2', { bank_row_id: 'bx', bank_row_round_id: 'other-round' })]
    const w = await mountTab()
    expect((w.find('[data-testid="invoice-i2"]').element as HTMLInputElement).disabled).toBe(true)
  })
})
