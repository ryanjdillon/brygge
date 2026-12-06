import { computed, type Ref } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { useApiClient, unwrap, ApiError } from '@/lib/apiClient'
import type { components } from '@/types/api'

export type PowerOutlet = components['schemas']['PowerOutlet']
export type PowerAssignment = components['schemas']['PowerAssignment']
export type PowerUsage = components['schemas']['PowerUsage']
export type PowerUsageCreated = components['schemas']['PowerUsageCreatedResponse']
export type UsageBilledFilter = 'unbilled' | 'billed' | ''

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
