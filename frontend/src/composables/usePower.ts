import { computed, type Ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { useApiClient, unwrap, ApiError } from '@/lib/apiClient'
import type { components } from '@/types/api'

export type PowerOutlet = components['schemas']['PowerOutlet']
export type PowerAssignment = components['schemas']['PowerAssignment']
export type PowerUsage = components['schemas']['PowerUsage']
export type PowerUsageCreated = components['schemas']['PowerUsageCreatedResponse']
export type PowerUsageAmounts = components['schemas']['PowerUsageAmountsResponse']
export type PowerUsageAmount = components['schemas']['PowerUsageAmount']
export type UsageBilledFilter = 'unbilled' | 'billed' | ''
export type PowerSettings = components['schemas']['PowerSettings']
export type PowerRound = components['schemas']['PowerRound']
export type PowerPreview = components['schemas']['PowerPreview']
export type PowerBankCandidate = components['schemas']['PowerBankCandidate']
export type PowerInvoiceCandidate = components['schemas']['PowerInvoiceCandidate']
export type PowerIssueResult = components['schemas']['PowerIssueResult']

/** The refusal codes of /admin/power; the SPA words each under power.errors. */
export const POWER_ERROR_CODES = [
  'not_found',
  'member_not_found',
  'invalid_label',
  'invalid_note',
  'label_taken',
  'outlet_assigned',
  'outlet_not_assigned',
  'outlet_inactive',
  'outlet_ambiguous',
  'invalid_kwh',
  'invalid_date',
  'duplicate_reading',
  'usage_billed',
  'reading_before_assignment',
  'invalid_settings',
  'invalid_period',
  'invalid_amount',
  'round_exists',
  'round_issued',
  'bank_row_taken',
  'bank_row_not_candidate',
  'bank_row_invoice_counted',
  'invoice_not_candidate',
  'invoice_taken',
  'invoice_bank_row_counted',
  'no_cost',
  'no_purchased_kwh',
  'preview_changed',
  'nothing_to_bill',
] as const

/** The locale key for an error from /admin/power. */
export function powerErrorKey(e: unknown, codes: readonly string[] = POWER_ERROR_CODES): string {
  const code = e instanceof ApiError ? e.code : undefined
  return code && codes.includes(code) ? `power.errors.${code}` : 'power.errors.generic'
}

/** kWh the person typed ("312", "312,5", "312.5"), or null when it is not a reading. */
export function parseKWh(text: string): number | null {
  const t = text.trim().replace(/\s/g, '').replace(',', '.')
  if (!/^\d+(\.\d{1,3})?$/.test(t)) return null
  const n = Number(t)
  return Number.isFinite(n) && n > 0 && n <= 100000 ? n : null
}

/** Today as YYYY-MM-DD in the browser's time zone. */
export function todayISO(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/** A YYYY-MM-DD date as the Norwegian dd.mm.yyyy. */
export function formatDateNo(iso: string | null | undefined): string {
  if (!iso) return ''
  const [y, m, d] = iso.slice(0, 10).split('-')
  return `${d}.${m}.${y}`
}

const OUTLETS_KEY = ['admin', 'power', 'outlets'] as const
const USAGE_KEY = ['admin', 'power', 'usage'] as const
const USAGE_AMOUNTS_KEY = ['admin', 'power', 'usage-amounts'] as const

/** Outlets and usage of /admin/power (BRY-721). */
export function usePowerOutlets() {
  const client = useApiClient()
  return useQuery({
    queryKey: OUTLETS_KEY,
    queryFn: async () => unwrap(await client.GET('/api/v1/admin/power/outlets')).outlets,
  })
}

export function usePowerUsage(billed: Ref<UsageBilledFilter>) {
  const client = useApiClient()
  return useQuery({
    queryKey: computed(() => [...USAGE_KEY, billed.value]),
    queryFn: async () =>
      unwrap(
        await client.GET('/api/v1/admin/power/usage', {
          params: {
            query: {
              limit: 500,
              ...(billed.value ? { billed: billed.value } : {}),
            },
          },
        }),
      ),
  })
}

/**
 * What each reading of the Forbruk list costs the member (BRY-760), for the
 * same filter as usePowerUsage. The server answers only the money roles, so
 * the caller enables it only for them. The amounts come from the server,
 * computed by the same function as the round preview.
 */
export function usePowerUsageAmounts(billed: Ref<UsageBilledFilter>, enabled: Ref<boolean>) {
  const client = useApiClient()
  return useQuery({
    queryKey: computed(() => [...USAGE_AMOUNTS_KEY, billed.value]),
    enabled,
    queryFn: async () =>
      unwrap(
        await client.GET('/api/v1/admin/power/usage/amounts', {
          params: {
            query: {
              limit: 500,
              ...(billed.value ? { billed: billed.value } : {}),
            },
          },
        }),
      ),
  })
}

export function usePowerWrites() {
  const client = useApiClient()
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: ['admin', 'power'] })

  async function after<T>(p: Promise<T>): Promise<T> {
    const v = await p
    await refresh()
    return v
  }

  return {
    refresh,
    createOutlet: (body: { label?: string; note?: string }) =>
      after(client.POST('/api/v1/admin/power/outlets', { body }).then(unwrap)),
    updateOutlet: (outletID: string, body: { label?: string; note?: string; active?: boolean }) =>
      after(
        client
          .PATCH('/api/v1/admin/power/outlets/{outletID}', {
            params: { path: { outletID } },
            body,
          })
          .then(unwrap),
      ),
    assignOutlet: (outletID: string, body: { user_id: string; assigned_on?: string }) =>
      after(
        client
          .POST('/api/v1/admin/power/outlets/{outletID}/assign', {
            params: { path: { outletID } },
            body,
          })
          .then(unwrap),
      ),
    releaseOutlet: (outletID: string, body: { released_on?: string }) =>
      after(
        client
          .POST('/api/v1/admin/power/outlets/{outletID}/release', {
            params: { path: { outletID } },
            body,
          })
          .then(unwrap),
      ),
    listAssignments: async (outletID: string) =>
      unwrap(
        await client.GET('/api/v1/admin/power/outlets/{outletID}/assignments', {
          params: { path: { outletID } },
        }),
      ).assignments,
    createUsage: (body: { user_id: string; outlet_id?: string; reading_date: string; kwh: number; note?: string }) =>
      after(client.POST('/api/v1/admin/power/usage', { body }).then(unwrap)),
    updateUsage: (usageID: string, body: { reading_date?: string; kwh?: number; note?: string }) =>
      after(
        client
          .PATCH('/api/v1/admin/power/usage/{usageID}', {
            params: { path: { usageID } },
            body,
          })
          .then(unwrap),
      ),
    deleteUsage: (usageID: string) =>
      after(
        client
          .DELETE('/api/v1/admin/power/usage/{usageID}', {
            params: { path: { usageID } },
          })
          .then(unwrap),
      ),
  }
}

/** An amount the person typed in kroner ("1500", "1 500,50"), or null. Zero is allowed. */
export function parseAmount(text: string): number | null {
  const t = text.trim().replace(/\s/g, '').replace(',', '.')
  if (t === '') return 0
  if (!/^\d+(\.\d{1,2})?$/.test(t)) return null
  const n = Number(t)
  return Number.isFinite(n) ? n : null
}

/** kWh as Norwegian text, up to three decimals ("1 234,75"). */
export function formatKWh(n: number | null | undefined): string {
  return (n ?? 0).toLocaleString('nb-NO', { maximumFractionDigits: 3 })
}

/** A krone amount as Norwegian text with two decimals. */
export function formatKr(n: number | null | undefined): string {
  return (n ?? 0).toLocaleString('nb-NO', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
}

/**
 * Billing rounds of /admin/power (BRY-722). Every write is behind the
 * accounting moneyGate, so the caller asks for the step-up
 * (ensureFreshTotp) on the click; the typed client re-prompts and replays
 * if the window lapses in between.
 */
export function usePowerBilling() {
  const client = useApiClient()
  const qc = useQueryClient()
  const refresh = () => qc.invalidateQueries({ queryKey: ['admin', 'power'] })
  async function after<T>(p: Promise<T>): Promise<T> {
    const v = await p
    await refresh()
    return v
  }
  const path = (roundID: string) => ({ params: { path: { roundID } } })

  return {
    refresh,
    getSettings: async () => unwrap(await client.GET('/api/v1/admin/power/settings')),
    updateSettings: async (body: PowerSettings) => unwrap(await client.PUT('/api/v1/admin/power/settings', { body })),
    listRounds: async () => unwrap(await client.GET('/api/v1/admin/power/rounds')).rounds,
    getRound: async (roundID: string) =>
      unwrap(await client.GET('/api/v1/admin/power/rounds/{roundID}', path(roundID))),
    createRound: (body: { period_start?: string; period_end: string }) =>
      after(client.POST('/api/v1/admin/power/rounds', { body }).then(unwrap)),
    updateRound: (
      roundID: string,
      body: {
        period_start?: string
        period_end?: string
        manual_cost?: number
        manual_cost_note?: string
        purchased_kwh?: number
      },
    ) => after(client.PATCH('/api/v1/admin/power/rounds/{roundID}', { ...path(roundID), body }).then(unwrap)),
    deleteRound: (roundID: string) =>
      after(client.DELETE('/api/v1/admin/power/rounds/{roundID}', path(roundID)).then(unwrap)),
    listBankRows: async (roundID: string) =>
      unwrap(await client.GET('/api/v1/admin/power/rounds/{roundID}/bank-rows', path(roundID))).bank_rows,
    setBankRows: (roundID: string, ids: string[]) =>
      after(
        client
          .PUT('/api/v1/admin/power/rounds/{roundID}/bank-rows', { ...path(roundID), body: { bank_row_ids: ids } })
          .then(unwrap),
      ),
    listInvoices: async (roundID: string) =>
      unwrap(await client.GET('/api/v1/admin/power/rounds/{roundID}/supplier-invoices', path(roundID)))
        .supplier_invoices,
    setInvoices: (roundID: string, ids: string[]) =>
      after(
        client
          .PUT('/api/v1/admin/power/rounds/{roundID}/supplier-invoices', { ...path(roundID), body: { invoice_ids: ids } })
          .then(unwrap),
      ),
    preview: async (roundID: string) =>
      unwrap(await client.GET('/api/v1/admin/power/rounds/{roundID}/preview', path(roundID))),
    issue: (
      roundID: string,
      body: {
        due_date: string
        expected_unit_price: number
        expected_invoice_count: number
        expected_total: number
        expected_fingerprint: string
      },
    ) => after(client.POST('/api/v1/admin/power/rounds/{roundID}/issue', { ...path(roundID), body }).then(unwrap)),
  }
}
