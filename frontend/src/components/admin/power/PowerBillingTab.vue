<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { useCan } from '@/composables/useCan'
import { useFreshTotp } from '@/composables/useFreshTotp'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/stores/confirm'
import {
  usePowerBilling,
  powerErrorKey,
  parseAmount,
  parseKWh,
  formatKr,
  formatDateNo,
  todayISO,
  type PowerBankCandidate,
  type PowerInvoiceCandidate,
  type PowerPreview,
  type PowerRound,
  type PowerSettings,
} from '@/composables/usePower'

// Avregning (BRY-722): the treasurer's billing round. Every write is behind
// the accounting moneyGate, so each button asks for the step-up on the click
// (ensureFreshTotp) before anything else. The server computes the rate and
// the preview; the issue sends back what the preview showed, and a preview
// that no longer holds is refused (preview_changed).
const { t } = useI18n()
const toast = useToast()
const confirm = useConfirm()
const { can } = useCan()
const { ensureFreshTotp } = useFreshTotp()
const canEdit = can('money')
const api = usePowerBilling()

const loading = ref(true)
const loadFailed = ref(false)
const busy = ref(false)
const settings = ref<PowerSettings | null>(null)
const rounds = ref<PowerRound[]>([])
const draft = computed(() => rounds.value.find((r) => r.status === 'draft') ?? null)
const issued = computed(() => rounds.value.filter((r) => r.status === 'issued'))
const hasPrevious = computed(() => issued.value.length > 0)

// Settings form.
const markupText = ref('')
const minText = ref('')
const supplierText = ref('')
const settingsError = ref('')

// New round form.
const newStart = ref('')
const newEnd = ref(todayISO())

// Draft form.
const periodStart = ref('')
const periodEnd = ref('')
const manualCostText = ref('')
const manualNote = ref('')
const purchasedText = ref('')
const draftError = ref('')
const candidates = ref<PowerBankCandidate[]>([])
const ticked = ref<string[]>([])
// Supplier invoices (BRY-737): their amounts are cost and their kWh the
// purchased kWh unless one is typed.
const invoiceCands = ref<PowerInvoiceCandidate[]>([])
const tickedInvoices = ref<string[]>([])
const preview = ref<PowerPreview | null>(null)
const dueDate = ref('')

function fillDraft(r: PowerRound | null) {
  if (!r) return
  periodStart.value = r.period_start
  periodEnd.value = r.period_end
  manualCostText.value = r.manual_cost ? String(r.manual_cost).replace('.', ',') : ''
  manualNote.value = r.manual_cost_note
  purchasedText.value = r.purchased_kwh ? String(r.purchased_kwh).replace('.', ',') : ''
}

function inDays(n: number): string {
  const d = new Date()
  d.setDate(d.getDate() + n)
  const p = (x: number) => String(x).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

async function loadDraftDetails() {
  const r = draft.value
  if (!r) {
    candidates.value = []
    invoiceCands.value = []
    preview.value = null
    return
  }
  const [rows, invs, p] = await Promise.all([api.listBankRows(r.id), api.listInvoices(r.id), api.preview(r.id)])
  candidates.value = rows
  ticked.value = rows.filter((c) => c.selected).map((c) => c.id)
  invoiceCands.value = invs
  tickedInvoices.value = invs.filter((c) => c.selected).map((c) => c.id)
  preview.value = p
}

async function load() {
  loading.value = true
  loadFailed.value = false
  try {
    const [s, list] = await Promise.all([api.getSettings(), api.listRounds()])
    settings.value = s
    markupText.value = String(s.markup_percent).replace('.', ',')
    minText.value = String(s.min_invoice_amount).replace('.', ',')
    supplierText.value = s.supplier_match
    rounds.value = list
    fillDraft(draft.value)
    if (!dueDate.value) dueDate.value = inDays(14)
    await loadDraftDetails()
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

onMounted(load)

// run asks for the step-up, then runs one write; a refusal is worded from
// its code into the given error ref.
async function run(errorRef: { value: string }, fn: () => Promise<unknown>, done?: string): Promise<boolean> {
  if (busy.value) return false
  busy.value = true
  errorRef.value = ''
  try {
    if (!(await ensureFreshTotp())) return false
    await fn()
    if (done) toast.success(done)
    return true
  } catch (e) {
    errorRef.value = t(powerErrorKey(e))
    return false
  } finally {
    busy.value = false
  }
}

async function saveSettings() {
  const markup = parseAmount(markupText.value)
  const min = parseAmount(minText.value)
  if (markup === null || min === null) {
    settingsError.value = t('power.errors.invalid_settings')
    return
  }
  const ok = await run(
    settingsError,
    async () => {
      settings.value = await api.updateSettings({
        markup_percent: markup,
        min_invoice_amount: min,
        supplier_match: supplierText.value.trim(),
      })
    },
    t('power.billing.settingsSaved'),
  )
  if (ok) await load()
}

async function createRound() {
  const ok = await run(
    draftError,
    () =>
      api.createRound({
        period_end: newEnd.value,
        ...(!hasPrevious.value && newStart.value ? { period_start: newStart.value } : {}),
      }),
    t('power.billing.roundCreated'),
  )
  if (ok) await load()
}

async function saveDraft() {
  const r = draft.value
  if (!r) return
  const manual = parseAmount(manualCostText.value)
  const purchased = purchasedText.value.trim() === '' ? 0 : parseKWh(purchasedText.value)
  if (manual === null) {
    draftError.value = t('power.errors.invalid_amount')
    return
  }
  if (purchased === null) {
    draftError.value = t('power.errors.invalid_kwh')
    return
  }
  const ok = await run(
    draftError,
    async () => {
      await api.updateRound(r.id, {
        ...(r.start_fixed ? {} : { period_start: periodStart.value }),
        period_end: periodEnd.value,
        manual_cost: manual,
        manual_cost_note: manualNote.value,
        purchased_kwh: purchased,
      })
      // Invoices first: a ticked invoice unticks the bank row that paid it,
      // and an unticked one frees its row for the bank row list.
      await api.setInvoices(r.id, tickedInvoices.value)
      await api.setBankRows(
        r.id,
        ticked.value.filter((id) => !coveredRows.value.has(id)),
      )
    },
    t('power.billing.draftSaved'),
  )
  if (ok) await load()
}

async function deleteDraft() {
  const r = draft.value
  if (!r || busy.value) return
  if (!(await ensureFreshTotp())) return
  const yes = await confirm({
    title: t('power.billing.deleteTitle'),
    body: t('power.billing.deleteBody'),
    confirmLabel: t('common.delete'),
    tone: 'danger',
  })
  if (!yes) return
  const ok = await run(draftError, () => api.deleteRound(r.id), t('power.billing.deleted'))
  if (ok) await load()
}

const issuedResult = ref<{ count: number; roundId: string } | null>(null)

async function issue() {
  const r = draft.value
  const p = preview.value
  if (!r || !p || p.unit_price == null || busy.value) return
  if (!(await ensureFreshTotp())) return
  const yes = await confirm({
    title: t('power.billing.issueTitle', { count: p.invoice_count }, p.invoice_count),
    body: t('power.billing.issueBody', {
      count: p.invoice_count,
      total: formatKr(p.total_amount),
      price: formatKr(p.unit_price),
      due: formatDateNo(dueDate.value),
    }),
    confirmLabel: t('power.billing.issue'),
    tone: 'warning',
  })
  if (!yes) return
  const unitPrice = p.unit_price
  const ok = await run(draftError, async () => {
    const res = await api.issue(r.id, {
      due_date: dueDate.value,
      expected_unit_price: unitPrice,
      expected_invoice_count: p.invoice_count,
      expected_total: p.total_amount,
      expected_fingerprint: p.fingerprint,
    })
    issuedResult.value = { count: res.invoices.length, roundId: res.round.id }
  })
  if (ok) {
    toast.success(t('power.billing.issued', { count: issuedResult.value?.count ?? 0 }, issuedResult.value?.count ?? 0))
  }
  await load()
}

function toggle(id: string, on: boolean) {
  ticked.value = on ? [...ticked.value, id] : ticked.value.filter((x) => x !== id)
}

function toggleInvoice(id: string, on: boolean) {
  tickedInvoices.value = on ? [...tickedInvoices.value, id] : tickedInvoices.value.filter((x) => x !== id)
}

// The bank rows that paid a ticked invoice: the invoice is the cost, so the
// row cannot count as well.
const coveredRows = computed(
  () =>
    new Set(
      invoiceCands.value
        .filter((c) => tickedInvoices.value.includes(c.id) && c.bank_row_id)
        .map((c) => c.bank_row_id as string),
    ),
)
const listedInvoiceRows = computed(() => new Set(invoiceCands.value.map((c) => c.bank_row_id).filter(Boolean)))

/** A row that paid a counted invoice: from this page's ticks, or another round's. */
function rowCovered(c: PowerBankCandidate): boolean {
  return coveredRows.value.has(c.id) || (c.invoice_counted && !listedInvoiceRows.value.has(c.id))
}

/** An invoice that cannot be ticked here: counted elsewhere, or its bank row is. */
function invoiceBlocked(c: PowerInvoiceCandidate): boolean {
  return !!c.taken_by || (!!c.bank_row_round_id && c.bank_row_round_id !== draft.value?.id)
}

const tickedSum = computed(() =>
  candidates.value
    .filter((c) => ticked.value.includes(c.id) && !rowCovered(c))
    .reduce((s, c) => s + c.amount, 0),
)
const tickedInvoiceSum = computed(() =>
  invoiceCands.value.filter((c) => tickedInvoices.value.includes(c.id)).reduce((s, c) => s + c.amount, 0),
)
const tickedInvoiceKWh = computed(() =>
  invoiceCands.value
    .filter((c) => tickedInvoices.value.includes(c.id))
    .reduce((s, c) => s + (c.kwh ?? 0), 0),
)
const billable = computed(() => preview.value?.members.filter((m) => !m.skipped) ?? [])
const skipped = computed(() => preview.value?.members.filter((m) => m.skipped) ?? [])

function kwh(n: number | null | undefined): string {
  return (n ?? 0).toLocaleString('nb-NO', { maximumFractionDigits: 3 })
}
</script>

<template>
  <section class="space-y-6" data-testid="power-billing">
    <p v-if="loading" class="text-sm text-gray-500">{{ t('common.loading') }}…</p>
    <div v-else-if="loadFailed" role="alert" class="rounded-md bg-red-50 p-3 text-sm text-red-700">
      {{ t('power.loadFailed') }}
      <button type="button" class="ml-2 min-h-11 underline" @click="load">{{ t('power.retry') }}</button>
    </div>
    <template v-else>
      <!-- Settings -->
      <form
        class="rounded-lg border border-gray-200 bg-white p-4"
        data-testid="power-settings"
        @submit.prevent="saveSettings"
      >
        <fieldset :disabled="!canEdit || busy" class="space-y-4">
          <legend class="text-base font-semibold text-gray-900">{{ t('power.billing.settingsTitle') }}</legend>
          <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.markup') }}
              <input
                v-model="markupText"
                type="text"
                inputmode="decimal"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.minimum') }}
              <input
                v-model="minText"
                type="text"
                inputmode="decimal"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.supplier') }}
              <input
                v-model="supplierText"
                type="text"
                maxlength="100"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
          </div>
          <p class="text-xs text-gray-500">{{ t('power.billing.settingsHint') }}</p>
          <p v-if="settingsError" role="alert" class="text-sm text-red-700">{{ settingsError }}</p>
          <button
            v-if="canEdit"
            type="submit"
            class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white sm:w-auto"
          >
            {{ t('common.save') }}
          </button>
        </fieldset>
      </form>

      <!-- No draft: start one -->
      <form
        v-if="!draft && canEdit"
        class="space-y-4 rounded-lg border border-gray-200 bg-white p-4"
        data-testid="round-create"
        @submit.prevent="createRound"
      >
        <h2 class="text-base font-semibold text-gray-900">{{ t('power.billing.newRound') }}</h2>
        <p class="text-sm text-gray-600">
          {{
            hasPrevious
              ? t('power.billing.startFromPrevious', { date: formatDateNo(issued[0].period_end) })
              : t('power.billing.firstRound')
          }}
        </p>
        <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
          <label v-if="!hasPrevious" class="block text-sm font-medium text-gray-700">
            {{ t('power.billing.periodStart') }}
            <input
              v-model="newStart"
              type="date"
              required
              class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            />
          </label>
          <label class="block text-sm font-medium text-gray-700">
            {{ t('power.billing.periodEnd') }}
            <input
              v-model="newEnd"
              type="date"
              required
              class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            />
          </label>
        </div>
        <p v-if="draftError" role="alert" class="text-sm text-red-700">{{ draftError }}</p>
        <button
          type="submit"
          :disabled="busy"
          class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white sm:w-auto"
        >
          {{ t('power.billing.startRound') }}
        </button>
      </form>

      <!-- The draft round -->
      <div v-if="draft" class="space-y-4 rounded-lg border border-brand-200 bg-white p-4" data-testid="round-draft">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h2 class="text-base font-semibold text-gray-900">{{ t('power.billing.draftTitle') }}</h2>
          <button
            v-if="canEdit"
            type="button"
            class="min-h-11 rounded-md border border-red-300 px-3 text-sm text-red-700"
            :disabled="busy"
            @click="deleteDraft"
          >
            {{ t('power.billing.deleteDraft') }}
          </button>
        </div>

        <fieldset :disabled="!canEdit || busy" class="space-y-4">
          <legend class="text-sm font-semibold text-gray-800">1. {{ t('power.billing.stepPeriod') }}</legend>
          <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.periodStart') }}
              <input
                v-model="periodStart"
                type="date"
                :disabled="draft.start_fixed"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm disabled:bg-gray-100"
              />
            </label>
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.periodEnd') }}
              <input
                v-model="periodEnd"
                type="date"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
          </div>
          <p class="text-xs text-gray-500">{{ t('power.billing.periodHint') }}</p>
        </fieldset>

        <fieldset :disabled="!canEdit || busy" class="space-y-3">
          <legend class="text-sm font-semibold text-gray-800">2. {{ t('power.billing.stepCost') }}</legend>
          <p v-if="!settings?.supplier_match" class="text-sm text-gray-600">{{ t('power.billing.noSupplier') }}</p>
          <p v-else-if="candidates.length === 0" class="text-sm text-gray-600">
            {{ t('power.billing.noCandidates', { text: settings.supplier_match }) }}
          </p>
          <ul v-else class="space-y-2" data-testid="bank-candidates">
            <li v-for="c in candidates" :key="c.id" class="rounded-md border border-gray-200 p-2">
              <label class="flex min-h-11 items-start gap-3 text-sm" :class="{ 'opacity-60': c.taken_by }">
                <input
                  type="checkbox"
                  class="mt-1 h-5 w-5"
                  :checked="ticked.includes(c.id) && !rowCovered(c)"
                  :disabled="!!c.taken_by || rowCovered(c)"
                  @change="toggle(c.id, ($event.target as HTMLInputElement).checked)"
                />
                <span class="min-w-0 flex-1">
                  <span class="block font-medium text-gray-900"
                    >{{ formatDateNo(c.row_date) }} · {{ formatKr(c.amount) }} kr</span
                  >
                  <span class="block break-words text-gray-600">{{ c.counterpart }} {{ c.description }}</span>
                  <span v-if="c.taken_by" class="block text-xs text-amber-700">{{
                    t('power.billing.takenByOther')
                  }}</span>
                  <span v-else-if="rowCovered(c)" class="block text-xs text-amber-700">{{
                    t('power.billing.rowPaidInvoice')
                  }}</span>
                </span>
              </label>
            </li>
          </ul>
          <div class="space-y-2" data-testid="invoice-candidates">
            <p class="text-sm font-medium text-gray-800">{{ t('power.billing.invoicesTitle') }}</p>
            <p v-if="invoiceCands.length === 0" class="text-sm text-gray-600">{{ t('power.billing.noInvoices') }}</p>
            <ul v-else class="space-y-2">
              <li v-for="c in invoiceCands" :key="c.id" class="rounded-md border border-gray-200 p-2">
                <label class="flex min-h-11 items-start gap-3 text-sm" :class="{ 'opacity-60': invoiceBlocked(c) }">
                  <input
                    type="checkbox"
                    class="mt-1 h-5 w-5"
                    :checked="tickedInvoices.includes(c.id)"
                    :disabled="invoiceBlocked(c)"
                    :data-testid="`invoice-${c.id}`"
                    @change="toggleInvoice(c.id, ($event.target as HTMLInputElement).checked)"
                  />
                  <span class="min-w-0 flex-1">
                    <span class="block font-medium text-gray-900">
                      {{ c.supplier_name }} {{ c.invoice_number }} · {{ formatKr(c.amount) }} kr ·
                      {{ c.kwh != null ? `${kwh(c.kwh)} kWh` : t('power.billing.costOnly') }}
                    </span>
                    <span class="block text-gray-600">
                      {{
                        c.period_from && c.period_to
                          ? `${formatDateNo(c.period_from)}–${formatDateNo(c.period_to)}`
                          : formatDateNo(c.invoice_date)
                      }}
                    </span>
                    <span v-if="c.taken_by" class="block text-xs text-amber-700">{{
                      t('power.billing.takenByOther')
                    }}</span>
                    <span v-else-if="invoiceBlocked(c)" class="block text-xs text-amber-700">{{
                      t('power.billing.invoiceRowElsewhere')
                    }}</span>
                  </span>
                </label>
              </li>
            </ul>
            <p class="text-sm text-gray-700">
              {{ t('power.billing.tickedInvoiceSum', { amount: formatKr(tickedInvoiceSum), kwh: kwh(tickedInvoiceKWh) }) }}
            </p>
          </div>
          <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.manualCost') }}
              <input
                v-model="manualCostText"
                type="text"
                inputmode="decimal"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.manualNote') }}
              <input
                v-model="manualNote"
                type="text"
                maxlength="500"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
          </div>
          <p class="text-sm text-gray-700">{{ t('power.billing.tickedSum', { amount: formatKr(tickedSum) }) }}</p>
        </fieldset>

        <fieldset :disabled="!canEdit || busy" class="space-y-3">
          <legend class="text-sm font-semibold text-gray-800">3. {{ t('power.billing.stepPurchased') }}</legend>
          <label class="block text-sm font-medium text-gray-700">
            {{ t('power.billing.purchasedKWh') }}
            <input
              v-model="purchasedText"
              type="text"
              inputmode="decimal"
              class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm md:w-1/2"
            />
          </label>
          <p class="text-xs text-gray-500">{{ t('power.billing.purchasedHint') }}</p>
          <p v-if="tickedInvoiceKWh > 0" class="text-xs text-gray-600" data-testid="purchased-from-invoices">
            {{ t('power.billing.purchasedFromInvoices', { kwh: kwh(tickedInvoiceKWh) }) }}
          </p>
        </fieldset>

        <p v-if="draftError" role="alert" class="text-sm text-red-700" data-testid="draft-error">{{ draftError }}</p>
        <button
          v-if="canEdit"
          type="button"
          class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white sm:w-auto"
          :disabled="busy"
          data-testid="draft-save"
          @click="saveDraft"
        >
          {{ t('power.billing.saveAndPreview') }}
        </button>

        <!-- Preview -->
        <div v-if="preview" class="space-y-3 border-t border-gray-200 pt-4" data-testid="round-preview">
          <h3 class="text-sm font-semibold text-gray-800">4. {{ t('power.billing.stepPreview') }}</h3>
          <p
            v-if="preview.missing.length > 0"
            class="rounded-md bg-amber-50 p-3 text-sm text-amber-800"
            data-testid="preview-missing"
          >
            {{ t('power.billing.missing') }}
            <span v-for="m in preview.missing" :key="m" class="ml-1">{{ t(`power.billing.missing_${m}`) }}</span>
          </p>
          <p
            v-for="w in preview.warnings"
            :key="w"
            role="alert"
            class="rounded-md bg-amber-50 p-3 text-sm text-amber-800"
            :data-testid="`preview-warning-${w}`"
          >
            {{ t(`power.billing.warning_${w}`) }}
          </p>
          <dl class="grid grid-cols-1 gap-2 text-sm sm:grid-cols-2 lg:grid-cols-3">
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.costTotal') }}</dt>
              <dd class="font-medium">{{ formatKr(preview.cost_total) }} kr</dd>
            </div>
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.baseRate') }}</dt>
              <dd class="font-medium">
                {{
                  preview.base_rate != null
                    ? preview.base_rate.toLocaleString('nb-NO', { maximumFractionDigits: 5 })
                    : '–'
                }}
                kr/kWh
              </dd>
            </div>
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.unitPrice', { markup: preview.markup_percent }) }}</dt>
              <dd class="font-medium" data-testid="unit-price">
                {{ preview.unit_price != null ? formatKr(preview.unit_price) : '–' }} kr/kWh
              </dd>
            </div>
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.billedVsPurchased') }}</dt>
              <dd class="font-medium">{{ kwh(preview.billed_kwh) }} / {{ kwh(preview.purchased_kwh) }} kWh</dd>
            </div>
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.totalAmount') }}</dt>
              <dd class="font-medium">{{ formatKr(preview.total_amount) }} kr</dd>
            </div>
            <div class="rounded-md bg-gray-50 p-2">
              <dt class="text-gray-500">{{ t('power.billing.minimumShort') }}</dt>
              <dd class="font-medium">{{ formatKr(preview.min_invoice_amount) }} kr</dd>
            </div>
          </dl>

          <ul class="space-y-2">
            <li
              v-for="m in billable"
              :key="m.user_id"
              class="rounded-md border border-gray-200 p-3 text-sm"
              data-testid="preview-member"
            >
              <div class="flex flex-wrap justify-between gap-2 font-medium">
                <span>{{ m.member_name }}</span>
                <span>{{ kwh(m.billed_kwh) }} kWh · {{ formatKr(m.amount) }} kr</span>
              </div>
              <ul class="mt-1 space-y-0.5 text-gray-600">
                <li v-for="l in m.lines" :key="l.usage_id" class="break-words">{{ l.description }}</li>
              </ul>
            </li>
          </ul>
          <div v-if="skipped.length > 0" class="rounded-md bg-gray-50 p-3 text-sm" data-testid="preview-skipped">
            <p class="font-medium text-gray-800">
              {{
                t(
                  'power.billing.skipped',
                  { count: preview.skipped_count, kwh: kwh(preview.skipped_kwh) },
                  preview.skipped_count,
                )
              }}
            </p>
            <ul class="mt-1 text-gray-600">
              <li v-for="m in skipped" :key="m.user_id">
                {{ m.member_name }}: {{ kwh(m.billed_kwh) }} kWh · {{ formatKr(m.amount) }} kr
              </li>
            </ul>
          </div>

          <div v-if="canEdit && preview.missing.length === 0" class="flex flex-col gap-3 md:flex-row md:items-end">
            <label class="block text-sm font-medium text-gray-700">
              {{ t('power.billing.dueDate') }}
              <input
                v-model="dueDate"
                type="date"
                required
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              />
            </label>
            <button
              type="button"
              class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white md:w-auto"
              :disabled="busy || preview.invoice_count === 0"
              data-testid="round-issue"
              @click="issue"
            >
              {{ t('power.billing.issueCount', { count: preview.invoice_count }, preview.invoice_count) }}
            </button>
          </div>
        </div>
      </div>

      <p v-if="issuedResult" class="rounded-md bg-green-50 p-3 text-sm text-green-800" role="status">
        {{ t('power.billing.issued', { count: issuedResult.count }, issuedResult.count) }}
        <RouterLink to="/admin/accounting/faktura" class="ml-1 inline-flex min-h-11 items-center underline">
          {{ t('power.billing.openFaktura') }}
        </RouterLink>
      </p>

      <!-- Issued rounds -->
      <div class="space-y-2">
        <h2 class="text-base font-semibold text-gray-900">{{ t('power.billing.history') }}</h2>
        <p v-if="issued.length === 0" class="text-sm text-gray-500">{{ t('power.billing.noHistory') }}</p>
        <ul v-else class="space-y-2">
          <li
            v-for="r in issued"
            :key="r.id"
            class="rounded-md border border-gray-200 bg-white p-3 text-sm"
            data-testid="round-issued"
          >
            <p class="font-medium text-gray-900">
              {{ formatDateNo(r.period_start) }} – {{ formatDateNo(r.period_end) }}
            </p>
            <p class="text-gray-600">
              {{
                t('power.billing.issuedSummary', {
                  count: r.invoice_count ?? 0,
                  kwh: kwh(r.billed_kwh),
                  price: formatKr(r.unit_price),
                  cost: formatKr(r.cost_total),
                })
              }}
            </p>
          </li>
        </ul>
      </div>
    </template>
  </section>
</template>
