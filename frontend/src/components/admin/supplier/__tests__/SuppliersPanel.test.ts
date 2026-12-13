import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import SuppliersPanel from '@/components/admin/supplier/SuppliersPanel.vue'
import { ApiError } from '@/lib/errors'
import type { Supplier } from '@/composables/useSupplierInvoices'

const { updateSupplier, createSupplier, ensureFreshTotp } = vi.hoisted(() => ({
  updateSupplier: vi.fn(),
  createSupplier: vi.fn(),
  ensureFreshTotp: vi.fn(),
}))

vi.mock('@/composables/useSupplierInvoices', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useSupplierInvoices')>()
  return { ...actual, useSupplierInvoices: () => ({ updateSupplier, createSupplier }) }
})
vi.mock('@/composables/useFreshTotp', () => ({ useFreshTotp: () => ({ ensureFreshTotp }) }))

// A synthetic supplier.
const supplier: Supplier = {
  id: 's1',
  name: 'Synthetic Power AS',
  parser_key: '',
  account_code: '6300',
  account_name: 'Strom',
  invoice_count: 0,
  suggested_account: '',
  bank_accounts: ['11112222333'],
  counterpart_match: '',
}

function mountPanel(canEdit = true) {
  return mountWithPlugins(SuppliersPanel, {
    props: { suppliers: [supplier], accounts: [], canEdit },
    global: { stubs: { AccountSelect: true } },
  })
}

describe('SuppliersPanel link rule (BRY-762)', () => {
  beforeEach(() => {
    updateSupplier.mockReset()
    ensureFreshTotp.mockReset()
    ensureFreshTotp.mockResolvedValue(true)
  })

  it('shows the stored account numbers and saves edited ones and the name match', async () => {
    const wrapper = mountPanel()
    const accounts = wrapper.get('[data-testid="bank-accounts-s1"]')
    expect((accounts.element as HTMLInputElement).value).toBe('11112222333')
    const save = wrapper.get('[data-testid="save-supplier-s1"]')
    expect(save.attributes('disabled')).toBeDefined()

    await accounts.setValue('1111.22.22333, 4444.55.55666')
    await wrapper.get('[data-testid="counterpart-match-s1"]').setValue('  synthpower ')
    expect(save.attributes('disabled')).toBeUndefined()
    await save.trigger('click')
    await flushPromises()

    expect(ensureFreshTotp).toHaveBeenCalledTimes(1)
    expect(updateSupplier).toHaveBeenCalledWith('s1', {
      name: 'Synthetic Power AS',
      account_code: '6300',
      bank_accounts: ['1111.22.22333', '4444.55.55666'],
      counterpart_match: 'synthpower',
    })
    expect(wrapper.emitted('changed')).toHaveLength(1)
  })

  it('words a refused account number', async () => {
    updateSupplier.mockRejectedValue(new ApiError(400, 'bad', 'invalid_bank_account'))
    const wrapper = mountPanel()
    await wrapper.get('[data-testid="bank-accounts-s1"]').setValue('12-34')
    await wrapper.get('[data-testid="save-supplier-s1"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('admin.supplierInvoices.errors.invalid_bank_account')
  })

  it('lets a board reader see but not change the rule', () => {
    const wrapper = mountPanel(false)
    expect(wrapper.find('[data-testid="save-supplier-s1"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="bank-accounts-s1"]').element.closest('fieldset')!.disabled).toBe(true)
  })
})
