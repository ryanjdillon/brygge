import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import SupplierInvoicesTab from '@/components/admin/supplier/SupplierInvoicesTab.vue'
import { uploadBatches } from '@/composables/useSupplierInvoices'

const client = {
  GET: vi.fn(),
  POST: vi.fn(),
  PATCH: vi.fn(),
  PUT: vi.fn(),
  DELETE: vi.fn(),
}
const fetchApi = vi.fn()
const askConfirm = vi.fn()
const ensureFreshTotp = vi.fn()

vi.mock('@/lib/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/apiClient')>()
  return { ...actual, useApiClient: () => client }
})
vi.mock('@/composables/useApi', () => ({ useApi: () => ({ fetchApi }) }))
vi.mock('@/composables/useAccounting', () => ({
  useAccountsList: () => ({ data: ref([]) }),
}))
vi.mock('@/stores/confirm', () => ({ useConfirm: () => askConfirm }))
vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp, totpAwareFetch: vi.fn() }),
}))

const ok = <T>(data: T, status = 200) => ({
  data,
  response: { ok: true, status, statusText: 'OK' },
})

// Synthetic invoices only.
const invoice = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  supplier_id: 's1',
  supplier_name: 'Eksempel Kraft AS',
  invoice_number: `90${id}`,
  invoice_date: '2026-03-05',
  due_date: '2026-03-20',
  period_from: null,
  period_to: null,
  amount: 812.5,
  kid: '',
  kwh: 400,
  pdf_filename: `${id}.pdf`,
  pdf_size: 1000,
  parse_source: 'parsed',
  parse_error: '',
  parser_key: 'fjordkraft',
  status: 'unmatched',
  missing: [] as string[],
  journal_entry_id: null,
  entry_number: null,
  bank_row_id: null,
  bank_row_date: null,
  created_at: '2026-03-06T10:00:00Z',
  ...extra,
})

const row = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  row_date: '2026-03-20',
  amount: 812.5,
  counterpart: 'Eksempel Kraft',
  description: 'AvtaleGiro',
  kid: '',
  kid_hit: true,
  number_hit: false,
  days_from_due: 0,
  booked_entry_id: null,
  booked_entry_number: null,
  ...extra,
})

function routeGET(path: string) {
  switch (path) {
    case '/api/v1/admin/accounting/supplier-invoices':
      return ok({
        items: [invoice('a'), invoice('b'), invoice('c', { status: 'incomplete', missing: ['due_date'] })],
      })
    case '/api/v1/admin/accounting/suppliers':
      return ok({
        items: [
          {
            id: 's1',
            name: 'Eksempel Kraft AS',
            parser_key: '',
            account_code: supplierAccount,
            account_name: 'Strøm',
            invoice_count: 3,
            suggested_account: '',
          },
        ],
      })
    case '/api/v1/admin/accounting/supplier-invoices/matches':
      return ok({
        items: [
          {
            invoice: invoice('a'),
            row: row('r1'),
            ambiguous: false,
            others: 0,
          },
          { invoice: invoice('b'), row: row('r2'), ambiguous: true, others: 1 },
        ],
      })
  }
  throw new Error(`unexpected GET ${path}`)
}

let supplierAccount = '6300'

beforeEach(() => {
  supplierAccount = '6300'
  vi.clearAllMocks()
  client.GET.mockImplementation(async (path: string) => routeGET(path))
  ensureFreshTotp.mockResolvedValue(true)
  askConfirm.mockResolvedValue(true)
})

const asTreasurer = {
  initialState: { auth: { user: { roles: ['treasurer'] } } },
}

async function mountTab(state = asTreasurer) {
  const w = mountWithPlugins(SupplierInvoicesTab, {
    piniaOptions: state,
    global: { stubs: { Teleport: true } },
  })
  await flushPromises()
  return w
}

describe('SupplierInvoicesTab', () => {
  it('says which supplier needs a cost account instead of opening the booking dialog', async () => {
    supplierAccount = ''
    const w = await mountTab()
    const button = w.find('[data-testid="supplier-book-button"]')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)
    expect(w.find('[data-testid="supplier-missing-account"]').text()).toContain('missingAccountBeforeBooking')
    await button.trigger('click')
    expect(askConfirm).not.toHaveBeenCalled()
  })

  it('ticks the clear proposals and leaves an ambiguous one for the treasurer', async () => {
    const w = await mountTab()
    expect((w.find('[data-testid="pick-a"]').element as HTMLInputElement).checked).toBe(true)
    expect((w.find('[data-testid="pick-b"]').element as HTMLInputElement).checked).toBe(false)
  })

  it('asks for the step-up, then the confirm, then books only the ticked matches', async () => {
    client.POST.mockResolvedValue(
      ok({
        results: [{ invoice_id: 'a', status: 'booked', voucher: 'attached' }],
      }),
    )
    const w = await mountTab()
    const order: string[] = []
    ensureFreshTotp.mockImplementation(async () => (order.push('totp'), true))
    askConfirm.mockImplementation(async () => (order.push('confirm'), true))
    await w.find('[data-testid="supplier-book-button"]').trigger('click')
    await flushPromises()
    expect(order).toEqual(['totp', 'confirm'])
    expect(client.POST).toHaveBeenCalledWith('/api/v1/admin/accounting/supplier-invoices/confirm', {
      body: { items: [{ invoice_id: 'a', bank_row_id: 'r1' }] },
    })
  })

  it('books nothing when the step-up or the confirm is declined', async () => {
    const w = await mountTab()
    ensureFreshTotp.mockResolvedValueOnce(false)
    await w.find('[data-testid="supplier-book-button"]').trigger('click')
    await flushPromises()
    askConfirm.mockResolvedValueOnce(false)
    await w.find('[data-testid="supplier-book-button"]').trigger('click')
    await flushPromises()
    expect(client.POST).not.toHaveBeenCalled()
  })

  it('hides every write from a board reader', async () => {
    const w = await mountTab({
      initialState: { auth: { user: { roles: ['board'] } } },
    })
    expect(w.find('[data-testid="supplier-upload"]').exists()).toBe(false)
    expect(w.find('[data-testid="supplier-book-button"]').exists()).toBe(false)
    expect(w.find('[data-testid="pick-a"]').exists()).toBe(false)
  })
})

describe('uploadBatches', () => {
  const file = (size: number) => ({ size }) as File
  it('splits by count and by size', () => {
    const files = Array.from({ length: 23 }, () => file(1))
    expect(uploadBatches(files).map((b) => b.length)).toEqual([10, 10, 3])
    const big = [file(30), file(30), file(5)]
    expect(uploadBatches(big, 10, 40).map((b) => b.length)).toEqual([1, 2])
  })
})
