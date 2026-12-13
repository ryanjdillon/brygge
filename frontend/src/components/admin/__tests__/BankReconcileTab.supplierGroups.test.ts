import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import BankReconcileTab from '@/components/admin/BankReconcileTab.vue'
import type { BankRowSummary } from '@/composables/useBankReconcile'

// Tildel groups the outgoing rows of a registered supplier (BRY-762). Two
// synthetic rows of one supplier and one row with no supplier.
const { icon, rows, assignAccount, assignAccountGroup, attachPostedVoucher, ensureFreshTotp, toastError, toastSuccess } =
  vi.hoisted(() => {
    const row = (id: string, amount: number, date: string, counterpart: string) => ({
      id,
      row_date: date,
      amount,
      kid_number: '',
      reference: 'SYN' + id,
      counterpart,
      description: 'Synthetic invoice ' + id,
      bank_account_code: '1920',
      likely_duplicate_of_matched: false,
      possible_double_payment: false,
      suggestion_count: 0,
      vipps_payout: false,
      provisional: false,
    })
    const mutation = () => ({ mutateAsync: vi.fn(), isPending: { value: false } })
    const power = { supplier_id: 's1', supplier_name: 'Synthetic Power AS', supplier_account_code: '6300' }
    return {
      icon: { template: '<span />' },
      rows: [
        { ...row('a', -1250, '2026-11-02', 'SYNTHPOWER'), ...power },
        row('b', -480.5, '2026-11-05', 'Someone Else'),
        { ...row('c', -310.25, '2026-11-09', 'SYNTHPOWER'), ...power },
      ] as BankRowSummary[],
      assignAccount: mutation(),
      assignAccountGroup: mutation(),
      attachPostedVoucher: vi.fn(),
      ensureFreshTotp: vi.fn(),
      toastError: vi.fn(),
      toastSuccess: vi.fn(),
    }
  })

vi.mock('@/composables/useFreshTotp', () => ({ useFreshTotp: () => ({ ensureFreshTotp }) }))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ error: toastError, success: toastSuccess, info: vi.fn(), warning: vi.fn() }),
}))

vi.mock('lucide-vue-next', () => ({
  ArrowDownLeft: icon,
  ArrowUpRight: icon,
  ArrowLeftRight: icon,
  Sparkles: icon,
  Search: icon,
  FileText: icon,
  Ban: icon,
  Undo2: icon,
  CheckSquare: icon,
  X: icon,
  ChevronDown: icon,
  ChevronRight: icon,
  Check: icon,
}))

vi.mock('@/composables/useBankReconcile', async () => {
  const actual = await vi.importActual<typeof import('@/composables/useBankReconcile')>(
    '@/composables/useBankReconcile',
  )
  const mutation = () => ({ mutateAsync: vi.fn(), isPending: ref(false) })
  return {
    ...actual,
    fetchBankRowPartners: vi.fn(async () => []),
    useBankUnmatchedRows: () => ({ data: ref(rows), isLoading: ref(false) }),
    useBankRowSuggestions: () => ({ data: ref({ invoices: [], accounts: [] }) }),
    useBankUnmatchedCountsByYear: () => ({ data: ref({}) }),
    useMissingVippsSettlements: () => ({ data: ref([]) }),
    useReconcileMutations: () => ({
      assignInvoice: mutation(),
      assignAccount,
      assignAccountGroup,
      dismiss: mutation(),
      unassign: mutation(),
      invalidate: vi.fn(),
    }),
    useAssignMultiInvoiceMutation: mutation,
    useVippsPerChargeEnabled: () => ({ data: ref(false) }),
    useUnreconciledVippsCharges: () => ({ data: ref([]) }),
    useVippsChargeMutations: () => ({
      assignInvoice: mutation(),
      bilag: mutation(),
      dismiss: mutation(),
      clearPayout: mutation(),
    }),
  }
})

vi.mock('@/composables/useAccounting', () => ({
  useFiscalPeriods: () => ({ data: ref([]) }),
  attachPostedVoucher,
  useAccountsList: () => ({
    data: ref([
      { code: '1920', name: 'Bankkonto drift', account_type: 'asset', is_active: true },
      { code: '6300', name: 'Strom', account_type: 'expense', is_active: true },
      { code: '6900', name: 'Telefon', account_type: 'expense', is_active: true },
    ]),
  }),
}))

function mountTab() {
  return mountWithPlugins(BankReconcileTab, { global: { stubs: { teleport: true } } })
}

function rowCard(wrapper: VueWrapper, text: string) {
  return wrapper.findAll('li').find((li) => li.text().includes(text))
}

async function openLagBilag(wrapper: VueWrapper, text: string) {
  const button = (key: string) => rowCard(wrapper, text)!.findAll('button').find((b) => b.text().includes(key))!
  await button('admin.bankReconcile.showSuggestions').trigger('click')
  await flushPromises()
  await button('admin.bankReconcile.lagBilag').trigger('click')
  await flushPromises()
}

describe('BankReconcileTab supplier groups', () => {
  beforeEach(() => {
    assignAccount.mutateAsync.mockReset()
    ensureFreshTotp.mockReset()
    ensureFreshTotp.mockResolvedValue(true)
  })

  it('shows a closed group per supplier with the count and the sum, and the rest flat', async () => {
    const wrapper = mountTab()
    const groups = wrapper.findAll('[data-testid="supplier-group"]')
    expect(groups).toHaveLength(1)
    expect(groups[0].text()).toContain('Synthetic Power AS')
    expect(groups[0].get('[data-testid="supplier-group-count"]').text()).toBe('admin.bankReconcile.supplierGroup.count')
    expect(groups[0].get('[data-testid="supplier-group-sum"]').text()).toMatch(/1[\s\u00a0.]?560,25/)
    // Closed: the group's rows are not listed; the row with no supplier is.
    expect(rowCard(wrapper, 'Synthetic invoice a')).toBeUndefined()
    expect(wrapper.get('[data-testid="flat-rows"]').text()).toContain('Synthetic invoice b')

    await groups[0].get('[data-testid="supplier-group-toggle"]').trigger('click')
    const group = wrapper.get('[data-testid="supplier-group"]')
    expect(group.text()).toContain('Synthetic invoice a')
    expect(group.text()).toContain('Synthetic invoice c')
    expect(wrapper.get('[data-testid="flat-rows"]').text()).not.toContain('Synthetic invoice a')
  })

  it('ticks every row of a group', async () => {
    const wrapper = mountTab()
    await wrapper.get('[data-testid="supplier-group-select"]').trigger('click')
    expect(wrapper.get('[data-testid="multi-select-bar"]').text()).toContain('2')
  })

  it('suggests the supplier account in Lag bilag, and still asks to confirm', async () => {
    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    const wrapper = mountTab()
    await wrapper.get('[data-testid="supplier-group-toggle"]').trigger('click')
    await openLagBilag(wrapper, 'Synthetic invoice a')

    const sug = wrapper.get('[data-testid="supplier-account-suggestion"]')
    expect(sug.text()).toContain('6300')
    expect(sug.text()).toContain('admin.bankReconcile.supplierGroup.suggestion')
    await wrapper.get('[data-testid="assign-supplier-account"]').trigger('click')
    await flushPromises()
    expect(assignAccount.mutateAsync).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="bilag-confirm-account"]').text()).toContain('6300')

    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(assignAccount.mutateAsync).toHaveBeenCalledWith(expect.objectContaining({ rowId: 'a', accountCode: '6300' }))
  })

  it('suggests nothing for a row with no supplier', async () => {
    const wrapper = mountTab()
    await openLagBilag(wrapper, 'Synthetic invoice b')
    expect(wrapper.find('[data-testid="supplier-account-suggestion"]').exists()).toBe(false)
  })
})
