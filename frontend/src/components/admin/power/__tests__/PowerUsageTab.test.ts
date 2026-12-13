import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { useQuery } from '@tanstack/vue-query'
import { mountWithPlugins } from '@/test/test-utils'
import MemberSearch from '@/components/members/MemberSearch.vue'
import PowerUsageTab from '@/components/admin/power/PowerUsageTab.vue'

const client = { GET: vi.fn(), POST: vi.fn(), PATCH: vi.fn(), DELETE: vi.fn() }
vi.mock('@/lib/apiClient', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/apiClient')>()
  return { ...actual, useApiClient: () => client }
})
vi.mock('@/stores/confirm', () => ({ useConfirm: () => vi.fn() }))

const ok = <T>(data: T) => ({
  data,
  response: { ok: true, status: 201, statusText: 'Created' },
})

const outlet = (id: string, label: string, userId: string | null) => ({
  id,
  label,
  is_placeholder: false,
  note: '',
  active: true,
  assignment: userId
    ? {
        id: `a-${id}`,
        outlet_id: id,
        user_id: userId,
        member_name: 'Synthetic Member',
        assigned_on: '2025-01-01',
        released_on: null,
      }
    : null,
  unbilled_kwh: 0,
  unbilled_count: 0,
})

const usage = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  outlet_id: 'o1',
  outlet_label: 'B-07',
  outlet_is_placeholder: false,
  user_id: 'm1',
  member_name: 'Synthetic Member',
  reading_date: '2025-10-14',
  kwh: 312.5,
  source: 'manual',
  note: '',
  entered_by_name: null,
  invoice_id: null,
  invoice_number: null,
  created_at: '2025-10-15T10:00:00Z',
  ...extra,
})

let outlets: ReturnType<typeof outlet>[] = []
let usageRows: ReturnType<typeof usage>[] = []
let amounts: Record<string, unknown> = {}
let amountsEnabled: { value: boolean } | undefined

afterEach(() => {
  vi.unstubAllGlobals()
})

beforeEach(() => {
  vi.clearAllMocks()
  // The auth store checks the session on start; a failed fetch would sign
  // the seeded user out before the reactive role checks run.
  vi.stubGlobal(
    'fetch',
    vi.fn(() => new Promise(() => {})),
  )
  outlets = [outlet('o1', 'B-07', 'm1')]
  usageRows = [usage('u1'), usage('u2', { invoice_id: 'inv-1', invoice_number: 1042 })]
  amounts = {
    price: {
      unit_price: 0.6,
      source: 'open_round',
      round_id: 'r1',
      period_start: '2025-01-01',
      period_end: '2025-12-31',
    },
    items: [
      { usage_id: 'u1', amount: 187.2, estimate: false },
      { usage_id: 'u2', amount: 150, estimate: false },
    ],
  }
  amountsEnabled = undefined
  vi.mocked(useQuery).mockImplementation(((opts: { queryKey: unknown; enabled?: { value: boolean } }) => {
    const key = JSON.stringify((opts.queryKey as { value?: unknown }).value ?? opts.queryKey)
    if (key.includes('usage-amounts')) amountsEnabled = opts.enabled
    const data = key.includes('outlets')
      ? outlets
      : key.includes('usage-amounts')
        ? amounts
        : { items: usageRows, limit: 500, offset: 0, has_more: false }
    return {
      data: ref(data),
      isLoading: ref(false),
      isError: ref(false),
      refetch: vi.fn(),
    }
  }) as unknown as typeof useQuery)
})

const asWriter = {
  initialState: { auth: { user: { roles: ['harbor_master'] } } },
}
const asReader = { initialState: { auth: { user: { roles: ['board'] } } } }
const asTreasurer = { initialState: { auth: { user: { roles: ['treasurer'] } } } }

async function mountTab(piniaOptions = asWriter) {
  const w = mountWithPlugins(PowerUsageTab, {
    piniaOptions,
    global: { stubs: { Teleport: true } },
  })
  await flushPromises()
  return w
}

describe('PowerUsageTab', () => {
  it('posts the quick entry with the kWh as typed with a decimal comma', async () => {
    client.POST.mockResolvedValue(ok({ usage: usage('u3'), new_outlet: null, new_assignment: null }))
    const w = await mountTab()
    await w.findComponent(MemberSearch).vm.$emit('update:modelValue', {
      id: 'm1',
      full_name: 'Synthetic Member',
      email: 'm1@example.invalid',
    })
    await w.find('[data-testid="usage-kwh"]').setValue('312,5')
    await w.find('[data-testid="usage-date"]').setValue('2025-10-14')
    await w.find('[data-testid="usage-entry"]').trigger('submit')
    await flushPromises()
    expect(client.POST).toHaveBeenCalledWith('/api/v1/admin/power/usage', {
      body: {
        user_id: 'm1',
        outlet_id: 'o1',
        reading_date: '2025-10-14',
        kwh: 312.5,
      },
    })
  })

  it('refuses a kWh that is not a number before it sends anything', async () => {
    const w = await mountTab()
    await w.findComponent(MemberSearch).vm.$emit('update:modelValue', {
      id: 'm1',
      full_name: 'Synthetic Member',
      email: 'x@example.invalid',
    })
    await w.find('[data-testid="usage-kwh"]').setValue('12 kwh')
    await w.find('[data-testid="usage-entry"]').trigger('submit')
    await flushPromises()
    expect(client.POST).not.toHaveBeenCalled()
    expect(w.find('[data-testid="usage-error"]').text()).toBe('power.errors.invalid_kwh')
  })

  it('asks for the outlet when the member has more than one', async () => {
    outlets = [outlet('o1', 'B-07', 'm1'), outlet('o2', 'B-08', 'm1')]
    const w = await mountTab()
    expect(w.find('[data-testid="usage-outlet"]').exists()).toBe(false)
    await w.findComponent(MemberSearch).vm.$emit('update:modelValue', {
      id: 'm1',
      full_name: 'Synthetic Member',
      email: 'x@example.invalid',
    })
    expect(w.find('[data-testid="usage-outlet"]').exists()).toBe(true)
  })

  it('says a member with no outlet gets a placeholder outlet', async () => {
    const w = await mountTab()
    await w.findComponent(MemberSearch).vm.$emit('update:modelValue', {
      id: 'm9',
      full_name: 'Other Member',
      email: 'x@example.invalid',
    })
    expect(w.find('[data-testid="no-outlet-hint"]').exists()).toBe(true)
  })

  it('shows a reader the list without the form or row actions', async () => {
    const w = await mountTab(asReader)
    expect(w.find('[data-testid="usage-entry"]').exists()).toBe(false)
    expect(w.findAll('[data-testid="usage-row"]')).toHaveLength(2)
    expect(w.find('[aria-label="common.edit"]').exists()).toBe(false)
  })

  it('offers edit only on unbilled rows and names the faktura of a billed one', async () => {
    const w = await mountTab()
    const [unbilled, billed] = w.findAll('[data-testid="usage-row"]')
    expect(unbilled.find('[aria-label="common.edit"]').exists()).toBe(true)
    expect(billed.find('[aria-label="common.edit"]').exists()).toBe(false)
    expect(billed.text()).toContain('power.usage.billedAs')
  })

  it('shows the treasurer the amount of each reading and the price per kWh', async () => {
    const w = await mountTab(asTreasurer)
    expect(amountsEnabled?.value).toBe(true)
    expect(w.find('[data-testid="amount-header"]').exists()).toBe(true)
    const [unbilled, billed] = w.findAll('[data-testid="usage-row"]')
    expect(unbilled.find('[data-testid="usage-amount"]').text()).toBe('187,20')
    expect(billed.find('[data-testid="usage-amount"]').text()).toBe('150,00')
    expect(w.find('[data-testid="amount-estimate"]').exists()).toBe(false)
    expect(w.find('[data-testid="usage-price"]').text()).toContain('power.usage.priceOpen')
  })

  it('marks an amount at the last round price as an estimate', async () => {
    amounts = {
      price: {
        unit_price: 0.55,
        source: 'last_round',
        round_id: 'r0',
        period_start: '2024-01-01',
        period_end: '2024-12-31',
      },
      items: [
        { usage_id: 'u1', amount: 171.6, estimate: true },
        { usage_id: 'u2', amount: 150, estimate: false },
      ],
    }
    const w = await mountTab(asTreasurer)
    const [unbilled, billed] = w.findAll('[data-testid="usage-row"]')
    expect(unbilled.find('[data-testid="amount-estimate"]').exists()).toBe(true)
    expect(unbilled.find('[data-testid="usage-amount"]').text()).toContain('171,60')
    expect(billed.find('[data-testid="amount-estimate"]').exists()).toBe(false)
    const price = w.find('[data-testid="usage-price"]').text()
    expect(price).toContain('power.usage.priceLast')
    expect(price).toContain('power.usage.estimateNote')
  })

  it('says a reading under the minimum waits for the next round', async () => {
    amounts = {
      ...amounts,
      items: [
        { usage_id: 'u1', amount: 6, estimate: true, waiting: true },
        { usage_id: 'u2', amount: 150, estimate: false, waiting: false },
      ],
    }
    const w = await mountTab(asTreasurer)
    const [unbilled, billed] = w.findAll('[data-testid="usage-row"]')
    expect(unbilled.find('[data-testid="amount-estimate"]').exists()).toBe(true)
    expect(unbilled.find('[data-testid="amount-waiting"]').text()).toBe('power.usage.waiting')
    expect(billed.find('[data-testid="amount-waiting"]').exists()).toBe(false)
  })

  it('shows a dash when no round has a price', async () => {
    amounts = {
      price: null,
      items: [
        { usage_id: 'u1', amount: null, estimate: false },
        { usage_id: 'u2', amount: 150, estimate: false },
      ],
    }
    const w = await mountTab(asTreasurer)
    const [unbilled] = w.findAll('[data-testid="usage-row"]')
    expect(unbilled.find('[data-testid="usage-amount"]').text()).toBe('–')
    expect(w.find('[data-testid="usage-price"]').text()).toContain('power.usage.priceNone')
  })

  it('shows the harbor master kWh only and does not ask for the amounts', async () => {
    const w = await mountTab(asWriter)
    expect(amountsEnabled?.value).toBe(false)
    expect(w.find('[data-testid="amount-header"]').exists()).toBe(false)
    expect(w.find('[data-testid="usage-amount"]').exists()).toBe(false)
    expect(w.find('[data-testid="usage-price"]').exists()).toBe(false)
  })
})
