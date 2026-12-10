import { describe, it, expect, vi, afterEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import EconomySettingsView from '@/views/admin/EconomySettingsView.vue'

const totpAwareFetch = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp: async () => true, totpAwareFetch }),
}))
vi.mock('@/composables/useCan', () => ({
  useCan: () => ({ can: () => true }),
}))

const settings = { has_faktura_logo: false, kid_check_method: 'mod11', faktura_accent_color: '#1e40af' }

function mountView() {
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, json: async () => settings })))
  return mountWithPlugins(EconomySettingsView, {
    global: { stubs: { BankAccountsPanel: true, ExemptionsSettingsPanel: true, FileInput: true } },
  })
}

describe('EconomySettingsView faktura accent colour', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    totpAwareFetch.mockReset()
  })

  it('reads the colour and saves a new one', async () => {
    totpAwareFetch.mockResolvedValue({ ok: true, text: async () => '' })
    const wrapper = mountView()
    await flushPromises()

    const text = wrapper.get('[data-testid="accent-color"] input[type="text"]')
    expect((text.element as HTMLInputElement).value).toBe('#1e40af')

    await text.setValue('#0F766E')
    await wrapper.get('[data-testid="accent-color-save"]').trigger('click')
    await flushPromises()

    const body = JSON.parse(String(totpAwareFetch.mock.calls[0][1].body))
    expect(body).toEqual({ faktura_accent_color: '#0F766E' })
    expect(wrapper.get('[data-testid="accent-color"]').text()).toContain('common.saved')
  })

  it('does not save an invalid colour', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="accent-color"] input[type="text"]').setValue('blue')
    const save = wrapper.get('[data-testid="accent-color-save"]')
    expect(save.attributes('disabled')).toBeDefined()
    expect(totpAwareFetch).not.toHaveBeenCalled()
  })

  it('resets to the default colour', async () => {
    totpAwareFetch.mockResolvedValue({ ok: true, text: async () => '' })
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="accent-color-reset"]').trigger('click')
    await flushPromises()

    const body = JSON.parse(String(totpAwareFetch.mock.calls[0][1].body))
    expect(body).toEqual({ faktura_accent_color: '' })
    const text = wrapper.get('[data-testid="accent-color"] input[type="text"]')
    expect((text.element as HTMLInputElement).value).toBe('#0e7c7b')
  })
})
