import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import BankReconcileTab from '@/components/admin/BankReconcileTab.vue'
import type { BankRowSummary, PartnerSuggestion, VippsCharge } from '@/composables/useBankReconcile'
import { ApiError } from '@/lib/errors'

// Lag bilag confirms before it posts and takes an optional voucher (BRY-763).
// Two synthetic outgoing rows with no partners.
const {
  icon,
  rows,
  partners,
  vipps,
  assignAccount,
  assignAccountGroup,
  vippsBilag,
  attachPostedVoucher,
  ensureFreshTotp,
  toastError,
  toastSuccess,
} = vi.hoisted(() => {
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
    return {
      icon: { template: '<span />' },
      rows: [
        row('a', -1250, '2026-11-02', 'Synthetic Power AS'),
        row('b', -480.5, '2026-11-05', 'Synthetic Phone AS'),
      ] as BankRowSummary[],
      partners: {} as Record<string, PartnerSuggestion[]>,
      vipps: { enabled: false, charges: [] as VippsCharge[] },
      assignAccount: mutation(),
      assignAccountGroup: mutation(),
      vippsBilag: mutation(),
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
    fetchBankRowPartners: vi.fn(async (id: string) => partners[id] ?? []),
    useBankUnmatchedRows: () => ({ data: ref(rows), isLoading: ref(false) }),
    useBankRowSuggestions: () => ({ data: ref(null) }),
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
    useVippsPerChargeEnabled: () => ({ data: ref(vipps.enabled) }),
    useUnreconciledVippsCharges: () => ({ data: ref(vipps.charges) }),
    useVippsChargeMutations: () => ({
      assignInvoice: mutation(),
      bilag: vippsBilag,
      dismiss: mutation(),
      clearPayout: mutation(),
      invalidate: vi.fn(),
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
      { code: '3900', name: 'Andre inntekter', account_type: 'revenue', is_active: true },
    ]),
  }),
}))

function lagBilagButton(wrapper: VueWrapper) {
  return wrapper.findAll('button').find((b) => b.text().includes('admin.bankReconcile.lagBilag'))!
}

async function openPicker(tick: number[]) {
  const wrapper = mountWithPlugins(BankReconcileTab, { global: { stubs: { teleport: true } } })
  const boxes = wrapper.findAll('input[type="checkbox"]')
  for (const i of tick) await boxes[i].setValue(true)
  await lagBilagButton(wrapper).trigger('click')
  await flushPromises()
  return wrapper
}

async function chooseAccount(wrapper: VueWrapper, code: string) {
  await wrapper.get(`[data-testid="assign-account-${code}"]`).trigger('click')
  await flushPromises()
}

async function pickFile(wrapper: VueWrapper, file: File) {
  const input = wrapper.get('[data-testid="bilag-confirm-file"]')
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
}

describe('BankReconcileTab Lag bilag confirm step', () => {
  beforeEach(() => {
    assignAccount.mutateAsync.mockReset()
    assignAccountGroup.mutateAsync.mockReset()
    vippsBilag.mutateAsync.mockReset()
    attachPostedVoucher.mockReset()
    for (const k of Object.keys(partners)) delete partners[k]
    vipps.enabled = false
    vipps.charges = []
    ensureFreshTotp.mockReset()
    ensureFreshTotp.mockResolvedValue(true)
    toastError.mockReset()
    toastSuccess.mockReset()
  })

  it('does not post when an account is chosen, and lists what it will book', async () => {
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')

    expect(ensureFreshTotp).toHaveBeenCalledTimes(1)
    expect(assignAccount.mutateAsync).not.toHaveBeenCalled()
    const confirm = wrapper.get('[data-testid="bilag-confirm"]')
    expect(confirm.get('[data-testid="bilag-confirm-account"]').text()).toContain('6300')
    expect(confirm.findAll('[data-testid="bilag-confirm-rows"] li')).toHaveLength(1)
    expect(confirm.text()).toContain('Synthetic Power AS')
    expect(confirm.text()).toContain('Synthetic invoice a')
    expect(wrapper.find('[data-testid="assign-account-6300"]').exists()).toBe(false)
  })

  it('posts only on Bekreft', async () => {
    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(assignAccount.mutateAsync).toHaveBeenCalledTimes(1)
    expect(assignAccount.mutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({ rowId: 'a', accountCode: '6300', description: 'Synthetic invoice a' }),
    )
    expect(attachPostedVoucher).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="bilag-confirm"]').exists()).toBe(false)
  })

  it('posts nothing on Tilbake or when the dialog closes', async () => {
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    await wrapper.get('[data-testid="bilag-confirm-back"]').trigger('click')
    expect(wrapper.find('[data-testid="bilag-confirm"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="assign-account-6300"]').exists()).toBe(true)

    await chooseAccount(wrapper, '6300')
    await wrapper.get('button[aria-label="common.close"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bilag-confirm"]').exists()).toBe(false)
    expect(assignAccount.mutateAsync).not.toHaveBeenCalled()
  })

  it('stays on the picker when the step-up is refused', async () => {
    ensureFreshTotp.mockResolvedValueOnce(false)
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    expect(wrapper.find('[data-testid="bilag-confirm"]').exists()).toBe(false)
  })

  it('attaches the chosen file to the posted bilag', async () => {
    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    const file = new File(['%PDF-1.4'], 'synthetic-invoice.pdf', { type: 'application/pdf' })
    await pickFile(wrapper, file)
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(attachPostedVoucher).toHaveBeenCalledWith('je-1', file)
    expect(assignAccount.mutateAsync.mock.invocationCallOrder[0]).toBeLessThan(
      attachPostedVoucher.mock.invocationCallOrder[0],
    )
    expect(toastSuccess).toHaveBeenCalledWith('admin.bankReconcile.confirm.attached')
  })

  it('says so when the file could not be attached after posting', async () => {
    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    attachPostedVoucher.mockRejectedValue(new Error('upload failed'))
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    await pickFile(wrapper, new File(['x'], 'synthetic.png', { type: 'image/png' }))
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(assignAccount.mutateAsync).toHaveBeenCalledTimes(1)
    expect(toastError).toHaveBeenCalledWith('admin.bankReconcile.confirm.attachFailed', 10000)
  })

  it('refuses a file larger than 10 MB before posting', async () => {
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    const big = new File(['x'], 'big.pdf', { type: 'application/pdf' })
    Object.defineProperty(big, 'size', { value: 11 << 20 })
    await pickFile(wrapper, big)
    expect(wrapper.text()).toContain('admin.bankReconcile.confirm.fileTooLarge')

    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(attachPostedVoucher).not.toHaveBeenCalled()
  })

  it('lists every ticked row, and gives each its own bilag and the file', async () => {
    assignAccount.mutateAsync
      .mockResolvedValueOnce({ journal_entry_id: 'je-a' })
      .mockResolvedValueOnce({ journal_entry_id: 'je-b' })
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const wrapper = await openPicker([0, 1])
    await chooseAccount(wrapper, '6300')

    const confirm = wrapper.get('[data-testid="bilag-confirm"]')
    expect(confirm.findAll('[data-testid="bilag-confirm-rows"] li')).toHaveLength(2)
    expect(confirm.text()).toContain('Synthetic Phone AS')
    expect(confirm.find('[data-testid="bilag-confirm-separate"]').exists()).toBe(true)

    const file = new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' })
    await pickFile(wrapper, file)
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(assignAccount.mutateAsync).toHaveBeenCalledTimes(2)
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-a', file)
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-b', file)
  })

  it('drops the chosen file when the treasurer goes back', async () => {
    assignAccount.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-1' })
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    await pickFile(wrapper, new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' }))
    await wrapper.get('[data-testid="bilag-confirm-back"]').trigger('click')
    await chooseAccount(wrapper, '6900')
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(assignAccount.mutateAsync).toHaveBeenCalledWith(expect.objectContaining({ accountCode: '6900' }))
    expect(attachPostedVoucher).not.toHaveBeenCalled()
  })

  it('posts once on a double click', async () => {
    let resolve!: (v: { journal_entry_id: string }) => void
    assignAccount.mutateAsync.mockReturnValue(new Promise((r) => (resolve = r)))
    const wrapper = await openPicker([0])
    await chooseAccount(wrapper, '6300')
    const submit = wrapper.get('[data-testid="bilag-confirm-submit"]')
    await submit.trigger('click')
    await submit.trigger('click')
    resolve({ journal_entry_id: 'je-1' })
    await flushPromises()
    expect(assignAccount.mutateAsync).toHaveBeenCalledTimes(1)
  })

  it('lists the partner row of a pair and attaches the file to the one bilag', async () => {
    partners.a = [
      {
        id: 'b', row_date: '2026-11-05', amount: 100, counterpart: 'Synthetic Power AS', description: 'Synthetic refund',
        strength: 'strong', reasons: ['same_account'], days_apart: 3, net: -1150,
      },
    ]
    assignAccountGroup.mutateAsync.mockResolvedValue({ journal_entry_id: 'je-g' })
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const wrapper = await openPicker([0])
    await wrapper.get('[data-testid="partner-option-b"]').setValue(true)
    await wrapper.get('[data-testid="assign-group-6300"]').trigger('click')
    await flushPromises()

    const confirm = wrapper.get('[data-testid="bilag-confirm"]')
    expect(confirm.findAll('[data-testid="bilag-confirm-rows"] li')).toHaveLength(2)
    expect(confirm.get('[data-testid="bilag-confirm-net"]').text()).toMatch(/1[\s\u00a0.]?150,00/)
    expect(confirm.find('[data-testid="bilag-confirm-separate"]').exists()).toBe(false)
    const file = new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' })
    await pickFile(wrapper, file)
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(assignAccountGroup.mutateAsync).toHaveBeenCalledWith(expect.objectContaining({ rowIds: ['a', 'b'] }))
    expect(attachPostedVoucher).toHaveBeenCalledTimes(1)
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-g', file)
  })

  it('keeps the bilag of the first row and its file when the second row is refused', async () => {
    assignAccount.mutateAsync
      .mockResolvedValueOnce({ journal_entry_id: 'je-a' })
      .mockRejectedValueOnce(new ApiError(409, 'Året er et referanseår', 'reference_period'))
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const wrapper = await openPicker([0, 1])
    await chooseAccount(wrapper, '6300')
    const file = new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' })
    await pickFile(wrapper, file)
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(attachPostedVoucher).toHaveBeenCalledTimes(1)
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-a', file)
    // Back on the account list with the row that is left; the booked row
    // is no longer ticked, so Bekreft cannot send it again.
    expect(wrapper.find('[data-testid="bilag-confirm"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="multi-select-bar"]').text()).toContain('1')
    await chooseAccount(wrapper, '6300')
    expect(wrapper.findAll('[data-testid="bilag-confirm-rows"] li')).toHaveLength(1)
    expect(wrapper.get('[data-testid="bilag-confirm"]').text()).toContain('Synthetic Phone AS')
  })

  it('attaches the file to the bilags posted before an error', async () => {
    assignAccount.mutateAsync
      .mockResolvedValueOnce({ journal_entry_id: 'je-a' })
      .mockRejectedValueOnce(new Error('boom'))
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const errorHandler = vi.fn()
    const wrapper = mountWithPlugins(BankReconcileTab, { global: { stubs: { teleport: true }, config: { errorHandler } } })
    const boxes = wrapper.findAll('input[type="checkbox"]')
    await boxes[0].setValue(true)
    await boxes[1].setValue(true)
    await lagBilagButton(wrapper).trigger('click')
    await flushPromises()
    await chooseAccount(wrapper, '6300')
    const file = new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' })
    await pickFile(wrapper, file)
    await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-a', file)
    expect(errorHandler).toHaveBeenCalled()
  })

  it('offers no file for a reference-year row', async () => {
    rows.push({ ...rows[0], id: 'ref', row_date: '2025-06-02', description: 'Synthetic old cost', reference_period: true })
    try {
      const wrapper = mountWithPlugins(BankReconcileTab, { global: { stubs: { teleport: true } } })
      const card = wrapper.findAll('li').find((li) => li.text().includes('Synthetic old cost'))!
      await card.get('[data-testid="bank-row-reference-book"]').trigger('click')
      await flushPromises()
      await chooseAccount(wrapper, '6300')
      expect(wrapper.find('[data-testid="bilag-confirm-file"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="bilag-confirm-no-voucher"]').exists()).toBe(true)
    } finally {
      rows.pop()
    }
  })

  it('confirms a Vipps charge bilag and attaches the file to its new entry only', async () => {
    vipps.enabled = true
    vipps.charges = [
      {
        id: 'v1', source: 'vipps', date: '2026-11-03', amount: 250, counterpart: 'Synthetic Payer',
        description: 'Synthetic walk-up', reference: '', suggestion_count: 0,
      },
    ]
    vippsBilag.mutateAsync
      .mockResolvedValueOnce({ entry_id: 'je-v', already_reconciled: false })
      .mockResolvedValueOnce({ entry_id: 'je-old', already_reconciled: true })
    attachPostedVoucher.mockResolvedValue({ attachment_url: 'k' })
    const file = new File(['%PDF-1.4'], 'synthetic.pdf', { type: 'application/pdf' })

    for (const want of [true, false]) {
      const wrapper = mountWithPlugins(BankReconcileTab, { global: { stubs: { teleport: true } } })
      const card = wrapper.findAll('li').find((li) => li.text().includes('Synthetic walk-up'))!
      await card.findAll('button').find((b) => b.text().includes('admin.bankReconcile.lagBilag'))!.trigger('click')
      await flushPromises()
      await chooseAccount(wrapper, '3900')
      expect(wrapper.get('[data-testid="bilag-confirm"]').text()).toContain('Synthetic Payer')
      expect(vippsBilag.mutateAsync).toHaveBeenCalledTimes(want ? 0 : 1)
      await pickFile(wrapper, file)
      await wrapper.get('[data-testid="bilag-confirm-submit"]').trigger('click')
      await flushPromises()
      wrapper.unmount()
    }
    expect(vippsBilag.mutateAsync).toHaveBeenCalledWith(expect.objectContaining({ rowId: 'v1', accountCode: '3900' }))
    expect(attachPostedVoucher).toHaveBeenCalledTimes(1)
    expect(attachPostedVoucher).toHaveBeenCalledWith('je-v', file)
  })
})
