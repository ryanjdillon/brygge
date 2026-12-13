<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Pencil, Trash2 } from 'lucide-vue-next'
import Modal from '@/components/ui/Modal.vue'
import MemberSearch, { type MemberHit } from '@/components/members/MemberSearch.vue'
import { ApiError } from '@/lib/apiClient'
import { useCan } from '@/composables/useCan'
import { useFeatures } from '@/composables/useFeatures'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/stores/confirm'
import {
  usePowerOutlets,
  usePowerUsage,
  usePowerUsageAmounts,
  usePowerWrites,
  powerErrorKey,
  parseKWh,
  formatDateNo,
  formatKr,
  todayISO,
  type PowerUsage,
  type PowerUsageAmount,
  type UsageBilledFilter,
} from '@/composables/usePower'

// Forbruk: the quick entry from the havnesjef's list (member, kWh used since
// the previous reading, reading date) and the list of readings. A member
// with no outlet gets a placeholder outlet on the server; a member with
// several must pick one. A billed row cannot change.
const { t } = useI18n()
const toast = useToast()
const confirm = useConfirm()
const { can } = useCan()
const canEdit = can('power')

const filter = ref<UsageBilledFilter>('unbilled')
const { data: page, isLoading, isError, refetch } = usePowerUsage(filter)
const { data: outlets } = usePowerOutlets()
const writes = usePowerWrites()

// The amount column (BRY-760) is for the roles that see Avregning; the
// server refuses the amounts to the others, the harbor master included.
const { isEnabled } = useFeatures()
const showAmounts = computed(() => can('money') && isEnabled('accounting'))
const { data: amounts } = usePowerUsageAmounts(filter, showAmounts)
const price = computed(() => amounts.value?.price ?? null)
const amountByUsage = computed(() => new Map((amounts.value?.items ?? []).map((a) => [a.usage_id, a])))
// A dash when there is no price or the reading has no faktura line yet.
function amountText(id: string): string {
  const a: PowerUsageAmount | undefined = amountByUsage.value.get(id)
  return a?.amount == null ? '–' : formatKr(a.amount)
}
function estimated(id: string): boolean {
  const a = amountByUsage.value.get(id)
  return !!a && a.estimate && a.amount != null
}
// The open round skips the member (under the minimum): the reading waits.
function waits(id: string): boolean {
  const a = amountByUsage.value.get(id)
  return !!a && a.waiting && a.amount != null
}
const hasEstimate = computed(() => rows.value.some((u) => estimated(u.id)))

const rows = computed(() => page.value?.items ?? [])
const unbilledKWh = computed(() => rows.value.filter((r) => !r.invoice_id).reduce((s, r) => s + r.kwh, 0))

function kwh(n: number): string {
  return n.toLocaleString('nb-NO', { maximumFractionDigits: 3 })
}

// Quick entry -------------------------------------------------------------------

const member = ref<MemberHit | null>(null)
const kwhText = ref('')
const readingDate = ref(todayISO())
const note = ref('')
const outletId = ref('')
const entryError = ref('')
const saving = ref(false)

// The member's active outlets, so a member with several can pick one.
const memberOutlets = computed(() =>
  (outlets.value ?? []).filter((o) => o.active && o.assignment && o.assignment.user_id === member.value?.id),
)
watch(member, () => {
  outletId.value = memberOutlets.value.length === 1 ? memberOutlets.value[0].id : ''
  entryError.value = ''
})

async function submitEntry() {
  if (saving.value || !member.value) return
  const value = parseKWh(kwhText.value)
  if (value === null) {
    entryError.value = t('power.errors.invalid_kwh')
    return
  }
  saving.value = true
  entryError.value = ''
  try {
    const res = await writes.createUsage({
      user_id: member.value.id,
      reading_date: readingDate.value,
      kwh: value,
      ...(outletId.value ? { outlet_id: outletId.value } : {}),
      ...(note.value.trim() ? { note: note.value.trim() } : {}),
    })
    toast.success(
      res.new_outlet
        ? t('power.usage.savedNewOutlet', {
            label: res.new_outlet.label,
            name: member.value.full_name,
          })
        : t('power.usage.saved'),
    )
    // Keep the date: a list is usually read on one day.
    member.value = null
    kwhText.value = ''
    note.value = ''
    outletId.value = ''
  } catch (e) {
    entryError.value = t(powerErrorKey(e))
    if (e instanceof ApiError && e.code === 'outlet_ambiguous') outletId.value = ''
  } finally {
    saving.value = false
  }
}

// Edit and delete ------------------------------------------------------------------

const editing = ref<PowerUsage | null>(null)
const editKWh = ref('')
const editDate = ref('')
const editNote = ref('')
const editError = ref('')

function openEdit(u: PowerUsage) {
  editing.value = u
  editKWh.value = String(u.kwh).replace('.', ',')
  editDate.value = u.reading_date
  editNote.value = u.note
  editError.value = ''
}

async function saveEdit() {
  if (!editing.value || saving.value) return
  const value = parseKWh(editKWh.value)
  if (value === null) {
    editError.value = t('power.errors.invalid_kwh')
    return
  }
  saving.value = true
  try {
    await writes.updateUsage(editing.value.id, {
      kwh: value,
      reading_date: editDate.value,
      note: editNote.value,
    })
    editing.value = null
    toast.success(t('power.usage.saved'))
  } catch (e) {
    editError.value = t(powerErrorKey(e))
  } finally {
    saving.value = false
  }
}

async function remove(u: PowerUsage) {
  if (saving.value) return
  const ok = await confirm({
    title: t('power.usage.deleteTitle'),
    body: t('power.usage.deleteBody', {
      name: u.member_name,
      kwh: kwh(u.kwh),
      date: formatDateNo(u.reading_date),
    }),
    confirmLabel: t('common.delete'),
    tone: 'danger',
  })
  if (!ok) return
  saving.value = true
  try {
    await writes.deleteUsage(u.id)
    toast.success(t('power.usage.deleted'))
  } catch (e) {
    toast.error(t(powerErrorKey(e)))
  } finally {
    saving.value = false
  }
}

const filters: { value: UsageBilledFilter; key: string }[] = [
  { value: 'unbilled', key: 'power.usage.filterUnbilled' },
  { value: 'billed', key: 'power.usage.filterBilled' },
  { value: '', key: 'power.usage.filterAll' },
]
</script>

<template>
  <section class="space-y-6" data-testid="power-usage">
    <form
      v-if="canEdit"
      class="space-y-4 rounded-lg border border-gray-200 bg-white p-4"
      data-testid="usage-entry"
      @submit.prevent="submitEntry"
    >
      <h2 class="text-base font-semibold text-gray-900">
        {{ t('power.usage.entryTitle') }}
      </h2>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <div class="md:col-span-2">
          <span class="block text-sm font-medium text-gray-700">{{ t('power.member') }}</span>
          <MemberSearch v-model="member" class="mt-1" />
          <p
            v-if="member && memberOutlets.length === 0"
            class="mt-1 text-xs text-gray-500"
            data-testid="no-outlet-hint"
          >
            {{ t('power.usage.noOutletHint') }}
          </p>
        </div>
        <label v-if="memberOutlets.length > 1" class="block text-sm font-medium text-gray-700 md:col-span-2">
          {{ t('power.usage.outlet') }}
          <select
            v-model="outletId"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            data-testid="usage-outlet"
          >
            <option value="" disabled>{{ t('power.usage.pickOutlet') }}</option>
            <option v-for="o in memberOutlets" :key="o.id" :value="o.id">
              {{ o.label }}
            </option>
          </select>
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.usage.kwh') }}
          <input
            v-model="kwhText"
            type="text"
            inputmode="decimal"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            data-testid="usage-kwh"
          />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.usage.readingDate') }}
          <input
            v-model="readingDate"
            type="date"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            data-testid="usage-date"
          />
        </label>
        <label class="block text-sm font-medium text-gray-700 md:col-span-2">
          {{ t('power.usage.note') }}
          <input
            v-model="note"
            type="text"
            maxlength="500"
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
      </div>
      <p class="text-xs text-gray-500">{{ t('power.usage.entryHint') }}</p>
      <p v-if="entryError" role="alert" class="text-sm text-red-700" data-testid="usage-error">
        {{ entryError }}
      </p>
      <button
        type="submit"
        class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white sm:w-auto"
        :disabled="saving || !member"
        data-testid="usage-submit"
      >
        {{ t('power.usage.save') }}
      </button>
    </form>

    <div class="space-y-3">
      <div class="flex flex-wrap items-center gap-2" role="group" :aria-label="t('power.usage.filterLabel')">
        <button
          v-for="f in filters"
          :key="f.value"
          type="button"
          class="min-h-11 rounded-full border px-4 text-sm"
          :class="filter === f.value ? 'border-brand-600 bg-brand-50 text-brand-800' : 'border-gray-300 text-gray-700'"
          :aria-pressed="filter === f.value"
          @click="filter = f.value"
        >
          {{ t(f.key) }}
        </button>
        <span
          v-if="filter === 'unbilled' && rows.length > 0"
          class="text-sm text-gray-600"
          data-testid="unbilled-total"
        >
          {{ t('power.usage.unbilledTotal', { kwh: kwh(unbilledKWh), count: rows.length }, rows.length) }}
        </span>
      </div>

      <div v-if="showAmounts && amounts" class="space-y-1 text-sm text-gray-700" data-testid="usage-price">
        <p v-if="!price">{{ t('power.usage.priceNone') }}</p>
        <p v-else>
          {{
            t(price.source === 'open_round' ? 'power.usage.priceOpen' : 'power.usage.priceLast', {
              price: formatKr(price.unit_price),
              from: formatDateNo(price.period_start),
              to: formatDateNo(price.period_end),
            })
          }}
        </p>
        <p v-if="hasEstimate" class="text-xs text-gray-500">{{ t('power.usage.estimateNote') }}</p>
      </div>

      <p v-if="isLoading" class="text-sm text-gray-500">{{ t('common.loading') }}…</p>
      <div v-else-if="isError" role="alert" class="rounded-md bg-red-50 p-3 text-sm text-red-700">
        {{ t('power.loadFailed') }}
        <button type="button" class="ml-2 min-h-11 underline" @click="refetch()">
          {{ t('power.retry') }}
        </button>
      </div>
      <p
        v-else-if="rows.length === 0"
        class="rounded-md border border-dashed border-gray-300 p-6 text-center text-sm text-gray-500"
      >
        {{ t('power.usage.empty') }}
      </p>
      <template v-else>
        <!-- Phones and tablets: one card per reading. -->
        <ul class="space-y-2 md:hidden">
          <li
            v-for="u in rows"
            :key="u.id"
            class="rounded-lg border border-gray-200 bg-white p-3"
            data-testid="usage-card"
          >
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <p class="font-medium text-gray-900">{{ u.member_name }}</p>
                <p class="text-sm text-gray-600">
                  {{ formatDateNo(u.reading_date) }} · {{ u.outlet_label }} · {{ kwh(u.kwh) }} kWh
                </p>
                <p v-if="showAmounts" class="text-sm tabular-nums text-gray-900" data-testid="usage-amount">
                  {{ t('power.usage.amount') }}:
                  <span v-if="estimated(u.id)" :title="t('power.usage.estimate')" data-testid="amount-estimate"
                    >≈ </span
                  >{{ amountText(u.id) }}
                  <span v-if="waits(u.id)" class="text-xs text-amber-700" data-testid="amount-waiting">
                    · {{ t('power.usage.waiting') }}</span
                  >
                </p>
                <p v-if="u.note" class="text-xs text-gray-500">{{ u.note }}</p>
              </div>
              <span
                class="shrink-0 rounded-full px-2 py-0.5 text-xs"
                :class="u.invoice_id ? 'bg-green-100 text-green-800' : 'bg-amber-100 text-amber-800'"
              >
                {{ u.invoice_id ? t('power.usage.billedAs', { number: u.invoice_number }) : t('power.usage.unbilled') }}
              </span>
            </div>
            <div v-if="canEdit && !u.invoice_id" class="mt-2 flex gap-2">
              <button
                type="button"
                class="inline-flex min-h-11 items-center gap-1 rounded-md border border-gray-300 px-3 text-sm"
                @click="openEdit(u)"
              >
                <Pencil class="h-4 w-4" /> {{ t('common.edit') }}
              </button>
              <button
                type="button"
                class="inline-flex min-h-11 items-center gap-1 rounded-md border border-red-300 px-3 text-sm text-red-700"
                @click="remove(u)"
              >
                <Trash2 class="h-4 w-4" /> {{ t('common.delete') }}
              </button>
            </div>
          </li>
        </ul>
        <!-- From md up: a table. -->
        <div class="hidden overflow-x-auto md:block">
          <table class="min-w-full divide-y divide-gray-200 text-sm">
            <thead class="bg-gray-50 text-left text-xs font-medium uppercase text-gray-500">
              <tr>
                <th class="px-3 py-2">{{ t('power.usage.readingDate') }}</th>
                <th class="px-3 py-2">{{ t('power.member') }}</th>
                <th class="px-3 py-2">{{ t('power.usage.outlet') }}</th>
                <th class="px-3 py-2 text-right">kWh</th>
                <th v-if="showAmounts" class="whitespace-nowrap px-3 py-2 text-right" data-testid="amount-header">
                  {{ t('power.usage.amount') }}
                </th>
                <th class="px-3 py-2">{{ t('power.usage.status') }}</th>
                <th v-if="canEdit" class="px-3 py-2">
                  <span class="sr-only">{{ t('power.usage.actions') }}</span>
                </th>
              </tr>
            </thead>
            <tbody class="divide-y divide-gray-100 bg-white">
              <tr v-for="u in rows" :key="u.id" data-testid="usage-row">
                <td class="whitespace-nowrap px-3 py-2">
                  {{ formatDateNo(u.reading_date) }}
                </td>
                <td class="px-3 py-2">
                  {{ u.member_name }}
                  <span v-if="u.note" class="block text-xs text-gray-500">{{ u.note }}</span>
                </td>
                <td class="px-3 py-2">
                  {{ u.outlet_label }}
                  <span v-if="u.outlet_is_placeholder" class="ml-1 text-xs text-amber-700"
                    >({{ t('power.outlets.placeholder') }})</span
                  >
                </td>
                <td class="px-3 py-2 text-right tabular-nums">
                  {{ kwh(u.kwh) }}
                </td>
                <td v-if="showAmounts" class="whitespace-nowrap px-3 py-2 text-right tabular-nums" data-testid="usage-amount">
                  <span
                    v-if="estimated(u.id)"
                    :title="t('power.usage.estimate')"
                    data-testid="amount-estimate"
                    >≈ </span
                  >{{ amountText(u.id) }}
                  <span v-if="waits(u.id)" class="block text-xs text-amber-700" data-testid="amount-waiting">{{
                    t('power.usage.waiting')
                  }}</span>
                </td>
                <td class="px-3 py-2">
                  <span
                    class="rounded-full px-2 py-0.5 text-xs"
                    :class="u.invoice_id ? 'bg-green-100 text-green-800' : 'bg-amber-100 text-amber-800'"
                  >
                    {{
                      u.invoice_id
                        ? t('power.usage.billedAs', {
                            number: u.invoice_number,
                          })
                        : t('power.usage.unbilled')
                    }}
                  </span>
                </td>
                <td v-if="canEdit" class="whitespace-nowrap px-3 py-2 text-right">
                  <template v-if="!u.invoice_id">
                    <button
                      type="button"
                      class="inline-flex min-h-11 min-w-11 items-center justify-center"
                      :aria-label="t('common.edit')"
                      @click="openEdit(u)"
                    >
                      <Pencil class="h-4 w-4" />
                    </button>
                    <button
                      type="button"
                      class="inline-flex min-h-11 min-w-11 items-center justify-center text-red-700"
                      :aria-label="t('common.delete')"
                      @click="remove(u)"
                    >
                      <Trash2 class="h-4 w-4" />
                    </button>
                  </template>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="page?.has_more" class="text-xs text-gray-500">
          {{ t('power.usage.hasMore') }}
        </p>
      </template>
    </div>

    <Modal
      :open="!!editing"
      :title="t('power.usage.editTitle')"
      full-screen-on-mobile
      @update:open="
        (v: boolean) => {
          if (!v) editing = null
        }
      "
    >
      <form class="space-y-4" data-testid="usage-editor" @submit.prevent="saveEdit">
        <p class="text-sm text-gray-700">{{ editing?.member_name }} · {{ editing?.outlet_label }}</p>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.usage.kwh') }}
          <input
            v-model="editKWh"
            type="text"
            inputmode="decimal"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.usage.readingDate') }}
          <input
            v-model="editDate"
            type="date"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.usage.note') }}
          <input
            v-model="editNote"
            type="text"
            maxlength="500"
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
        <p v-if="editError" role="alert" class="text-sm text-red-700">
          {{ editError }}
        </p>
        <div class="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <button type="button" class="min-h-11 rounded-md border border-gray-300 px-4 text-sm" @click="editing = null">
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white"
            :disabled="saving"
          >
            {{ t('common.save') }}
          </button>
        </div>
      </form>
    </Modal>
  </section>
</template>
