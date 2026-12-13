import { describe, it, expect, vi, afterEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import BankFeeSetting from '@/components/admin/BankFeeSetting.vue'

const totpAwareFetch = vi.hoisted(() => vi.fn())
const ensureFreshTotp = vi.hoisted(() => vi.fn(async () => true))
vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp, totpAwareFetch }),
}))

function mountSetting(props = { enabled: false, pattern: '^Transgebyr', maxAmount: 200 }) {
  const wrapper = mountWithPlugins(BankFeeSetting, { props })
  return {
    wrapper,
    enabled: () => wrapper.get('[data-testid="bank-fee-enabled"]'),
    pattern: () => wrapper.get('[data-testid="bank-fee-pattern"]'),
    cap: () => wrapper.get('[data-testid="bank-fee-max-amount"]'),
    save: () => wrapper.get('[data-testid="bank-fee-save"]'),
  }
}

// BRY-764: the bank fee rule's switch, pattern and cap, saved together.
describe('BankFeeSetting', () => {
  afterEach(() => {
    totpAwareFetch.mockReset()
    ensureFreshTotp.mockReset()
    ensureFreshTotp.mockImplementation(async () => true)
  })

  it('shows the stored values', () => {
    const s = mountSetting({ enabled: true, pattern: '(?i)gebyr', maxAmount: 50 })
    expect((s.enabled().element as HTMLInputElement).checked).toBe(true)
    expect((s.pattern().element as HTMLInputElement).value).toBe('(?i)gebyr')
    expect((s.cap().element as HTMLInputElement).value).toBe('50')
  })

  it('asks for a fresh TOTP first, then PATCHes the three fields and emits saved', async () => {
    totpAwareFetch.mockResolvedValue({ ok: true, text: async () => '' })
    const s = mountSetting()

    await s.enabled().setValue(true)
    await s.pattern().setValue('  ^Gebyr ')
    await s.cap().setValue('75,5')
    await s.save().trigger('click')
    await flushPromises()

    expect(ensureFreshTotp.mock.invocationCallOrder[0]).toBeLessThan(totpAwareFetch.mock.invocationCallOrder[0])
    const [url, init] = totpAwareFetch.mock.calls[0]
    expect(url).toBe('/api/v1/admin/settings/site')
    expect(init.method).toBe('PATCH')
    expect(JSON.parse(String(init.body))).toEqual({
      bank_fee_auto_book: true,
      bank_fee_pattern: '^Gebyr',
      bank_fee_max_amount: 75.5,
    })
    expect(s.wrapper.get('[role="status"]').text()).toBe('common.saved')
    expect(s.wrapper.emitted('saved')).toEqual([[{ enabled: true, pattern: '^Gebyr', maxAmount: 75.5 }]])
  })

  it('refuses an empty pattern or a cap out of range without calling the server', async () => {
    const s = mountSetting()
    await s.pattern().setValue('   ')
    await s.save().trigger('click')
    await flushPromises()
    expect(s.wrapper.get('[role="alert"]').text()).toBe('admin.economySettings.bankFeeInvalid')

    await s.pattern().setValue('^Transgebyr')
    await s.cap().setValue('0.001')
    await s.save().trigger('click')
    await flushPromises()
    expect(s.wrapper.find('[role="alert"]').exists()).toBe(true)

    await s.cap().setValue('1500')
    await s.save().trigger('click')
    await flushPromises()
    expect(s.wrapper.find('[role="alert"]').exists()).toBe(true)
    expect(ensureFreshTotp).not.toHaveBeenCalled()
    expect(totpAwareFetch).not.toHaveBeenCalled()
  })

  it('shows the server refusing the pattern in the box and keeps what was typed', async () => {
    totpAwareFetch.mockResolvedValue({
      ok: false,
      status: 400,
      text: async () => JSON.stringify({ error: 'bad', code: 'invalid_bank_fee_settings' }),
    })
    const s = mountSetting()
    await s.pattern().setValue('^(Transgebyr')
    await s.save().trigger('click')
    await flushPromises()

    expect(s.wrapper.get('[role="alert"]').text()).toBe('admin.economySettings.bankFeeInvalid')
    expect(s.pattern().attributes('aria-invalid')).toBe('true')
    expect((s.pattern().element as HTMLInputElement).value).toBe('^(Transgebyr')
    expect(s.wrapper.emitted('saved')).toBeUndefined()
    expect(s.wrapper.emitted('error')).toEqual([[null]])
  })

  it('sends nothing when the fresh TOTP check is declined', async () => {
    ensureFreshTotp.mockResolvedValue(false)
    const s = mountSetting()
    await s.enabled().setValue(true)
    await s.save().trigger('click')
    await flushPromises()
    expect(totpAwareFetch).not.toHaveBeenCalled()
    expect(s.wrapper.find('[role="status"]').exists()).toBe(false)
  })

  it('reports another failure in the box and to the page', async () => {
    totpAwareFetch.mockResolvedValue({ ok: false, status: 500, text: async () => 'boom' })
    const s = mountSetting()
    await s.save().trigger('click')
    await flushPromises()
    expect(s.wrapper.get('[role="alert"]').text()).toBe('500 boom')
    expect(s.wrapper.emitted('error')).toEqual([[null], ['500 boom']])
  })
})
