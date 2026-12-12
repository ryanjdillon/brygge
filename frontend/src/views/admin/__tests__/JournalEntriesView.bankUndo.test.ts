import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import JournalEntriesView from '@/views/admin/JournalEntriesView.vue'

// «Angre bilag» (BRY-735) on a bilag a bank row books: fresh TOTP at click
// time, the server's dry run, a confirm that lists what the undo touches,
// then the undo. A refusal is shown and nothing is posted. Synthetic data.
const { ensureFreshTotp, fetchApi, confirm, client, icon } = vi.hoisted(() => ({
  ensureFreshTotp: vi.fn(),
  fetchApi: vi.fn(),
  confirm: vi.fn(),
  client: { GET: vi.fn(), POST: vi.fn() },
  icon: { template: '<span />' },
}))

vi.mock('lucide-vue-next', () => ({
  Plus: icon, ChevronDown: icon, ChevronUp: icon, ChevronRight: icon, Send: icon, Ban: icon,
  Trash2: icon, RefreshCw: icon, Lock: icon, Unlock: icon, Search: icon, Paperclip: icon, Undo2: icon,
}))
vi.mock('@/composables/useFreshTotp', () => ({ useFreshTotp: () => ({ ensureFreshTotp }) }))
vi.mock('@/composables/useCan', () => ({ useCan: () => ({ can: () => true }) }))
vi.mock('@/composables/useApi', () => ({ useApi: () => ({ fetchApi }) }))
vi.mock('@/stores/confirm', () => ({ useConfirm: () => confirm, useConfirmStore: () => ({ checklistValues: [] }) }))
vi.mock('@/lib/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/apiClient')>()
  return { ...actual, useApiClient: () => client }
})
vi.mock('@tanstack/vue-query', async () => {
  const { ref } = await import('vue')
  type Handlers = { onSuccess?: (r: unknown) => void; onError?: (e: unknown) => void; onSettled?: () => void }
  return {
    useQuery: (opts: { queryFn: () => Promise<unknown> }) => {
      const data = ref<unknown>(undefined)
      void opts.queryFn().then((r) => { data.value = r })
      return { data, isLoading: ref(false), isError: ref(false), error: ref(null), refetch: vi.fn() }
    },
    useMutation: (opts: { mutationFn: (v: unknown) => Promise<unknown>; onSuccess?: (r: unknown) => void }) => ({
      mutate: (v: unknown, h: Handlers = {}) =>
        opts.mutationFn(v).then(
          (r) => { opts.onSuccess?.(r); h.onSuccess?.(r); h.onSettled?.() },
          (e) => { h.onError?.(e); h.onSettled?.() },
        ),
      isPending: ref(false),
    }),
    useQueryClient: () => ({ invalidateQueries: vi.fn() }),
  }
})

const ENTRY = {
  id: 'entry-1', entry_number: 126, entry_date: '2026-09-02', description: 'Refusjon (utbetaling): Synthetic Supplies AS',
  status: 'posted', source: 'bank_import', source_table: 'bank_import_rows', bank_row_id: 'row-out', lines: [],
}

const PREVIEW = {
  entries: [
    { id: 'entry-0', entry_number: 125, status: 'posted', entry_date: '2026-09-02', amount: 450, description: 'in' },
    { id: 'entry-1', entry_number: 126, status: 'posted', entry_date: '2026-09-02', amount: 450, description: 'out' },
  ],
  rows: [
    { id: 'row-in', row_date: '2026-09-01', amount: 450, description: 'Synthetic double payment', dismissed: true },
    { id: 'row-out', row_date: '2026-09-02', amount: -451.78, description: 'Synthetic Supplies AS', dismissed: false },
  ],
  fakturas: [],
  supplier_invoices: [{ id: 'si-1', supplier: 'Synthetic Supplies AS', invoice_number: 'SYN-1001', amount: 451.78 }],
  vipps_rows: 0,
  stripe_payout: false,
}

const ok = (data: unknown) => ({ data, response: { ok: true, status: 200 } })

function respond(url: string) {
  if (url.endsWith('/periods')) return Promise.resolve([{ id: 'p1', year: 2026, status: 'open' }])
  if (url.includes('/journal?')) return Promise.resolve([ENTRY])
  return Promise.resolve([])
}

describe('JournalEntriesView «Angre bilag»', () => {
  beforeEach(() => {
    ensureFreshTotp.mockReset().mockResolvedValue(true)
    fetchApi.mockReset().mockImplementation(respond)
    confirm.mockReset().mockResolvedValue(true)
    client.GET.mockReset().mockResolvedValue(ok(PREVIEW))
    client.POST.mockReset().mockResolvedValue(ok({ status: 'unassigned' }))
  })

  it('offers the undo instead of a void on a bank-linked bilag', async () => {
    const wrapper = mountWithPlugins(JournalEntriesView)
    await flushPromises()
    expect(wrapper.find('[data-testid="undo-bank-entry-entry-1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="void-entry-entry-1"]').exists()).toBe(false)
  })

  it('asks for a fresh TOTP before the preview and does nothing without it', async () => {
    ensureFreshTotp.mockResolvedValue(false)
    const wrapper = mountWithPlugins(JournalEntriesView)
    await flushPromises()
    await wrapper.get('[data-testid="undo-bank-entry-entry-1"]').trigger('click')
    await flushPromises()
    expect(ensureFreshTotp).toHaveBeenCalledOnce()
    expect(client.GET).not.toHaveBeenCalled()
    expect(client.POST).not.toHaveBeenCalled()
  })

  it('confirms with what the undo touches, then undoes the row', async () => {
    const wrapper = mountWithPlugins(JournalEntriesView)
    await flushPromises()
    await wrapper.get('[data-testid="undo-bank-entry-entry-1"]').trigger('click')
    await flushPromises()
    expect(client.GET).toHaveBeenCalledWith('/api/v1/admin/accounting/bank-rows/{rowID}/unassign-preview', {
      params: { path: { rowID: 'row-out' } },
    })
    expect(confirm).toHaveBeenCalledOnce()
    const asked = confirm.mock.calls[0][0]
    expect(asked.title).toContain('admin.accounting.bankUndo.title')
    // Two bilag reversed, two rows released (one back to Refusjoner), one
    // supplier invoice released.
    expect(asked.details).toHaveLength(5)
    expect(client.POST).toHaveBeenCalledWith('/api/v1/admin/accounting/bank-rows/{rowID}/unassign', {
      params: { path: { rowID: 'row-out' } },
      body: { confirm: true },
    })
  })

  it('shows a refusal and posts nothing', async () => {
    client.GET.mockResolvedValue(ok({ ...PREVIEW, refusal_code: 'period_closed', refusal: 'Bilag 126 er bokført i 2025, og året er lukket.' }))
    const wrapper = mountWithPlugins(JournalEntriesView)
    await flushPromises()
    await wrapper.get('[data-testid="undo-bank-entry-entry-1"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledOnce()
    expect(confirm.mock.calls[0][0].body).toContain('året er lukket')
    expect(client.POST).not.toHaveBeenCalled()
  })

  it('keeps the undo out of reach when cancelled', async () => {
    confirm.mockResolvedValue(false)
    const wrapper = mountWithPlugins(JournalEntriesView)
    await flushPromises()
    await wrapper.get('[data-testid="undo-bank-entry-entry-1"]').trigger('click')
    await flushPromises()
    expect(client.POST).not.toHaveBeenCalled()
  })
})
