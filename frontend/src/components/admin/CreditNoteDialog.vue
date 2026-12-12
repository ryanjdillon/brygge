<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Modal from '@/components/ui/Modal.vue'
import { formatNOK } from '@/lib/format'
import { useApiClient, unwrap } from '@/lib/apiClient'
import { useFreshTotp } from '@/composables/useFreshTotp'
import type { components } from '@/types/api'

// Make a credit note for part or all of a sent faktura (BRY-749). The caller
// asks for the TOTP step-up before opening it (the server gates the issue
// behind RequireFreshTOTP). Each line takes an amount up to what is left of
// it; the server checks every limit again under the faktura's lock. Kept
// apart from RefundOrderDialog: that one acts on a card payment, this one on
// a faktura's lines.
type Creditable = components['schemas']['CreditableInvoice']
type Issued = components['schemas']['IssuedCreditNote']

const props = defineProps<{ open: boolean; invoiceId: string; invoiceNumber: number }>()
const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'issued', value: Issued): void
}>()

const MAX_REASON = 200

const { t, locale } = useI18n()
const client = useApiClient()
const { totpAwareFetch } = useFreshTotp()

const data = ref<Creditable | null>(null)
const loading = ref(false)
const loadFailed = ref(false)
const chosen = ref<Record<string, boolean>>({})
const amounts = ref<Record<string, string>>({})
const reason = ref('')
const sendEmail = ref(true)
const submitted = ref(false)
const submitting = ref(false)
const errorText = ref('')

function money(amount: number) {
  return formatNOK(amount, { locale: locale.value })
}

// "750", "750,5" and "750.50" are kr; anything else is not a number.
function parseKr(text: string): number | null {
  const s = (text ?? '').trim().replace(/\s/g, '').replace(',', '.')
  if (!/^\d+(\.\d{1,2})?$/.test(s)) return null
  return Number(s)
}

async function load() {
  loading.value = true
  loadFailed.value = false
  data.value = null
  try {
    data.value = unwrap(
      await client.GET('/api/v1/admin/financials/invoices/{invoiceID}/credit-note', {
        params: { path: { invoiceID: props.invoiceId } },
      }),
    )
    chosen.value = {}
    amounts.value = {}
    // One line is the usual case: choose it, so only the amount is typed.
    const lines = data.value?.lines ?? []
    if (lines.length === 1 && lines[0].remaining > 0) chosen.value[lines[0].line_id] = true
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) return
    reason.value = ''
    sendEmail.value = true
    submitted.value = false
    errorText.value = ''
    void load()
  },
  { immediate: true },
)

const lines = computed(() => data.value?.lines ?? [])

function lineProblem(lineId: string, remaining: number): string {
  if (!chosen.value[lineId]) return ''
  const kr = parseKr(amounts.value[lineId] ?? '')
  if (kr === null || kr <= 0) return t('admin.creditNote.errors.amountRequired')
  if (kr > remaining + 1e-9) return t('admin.creditNote.errors.amountTooHigh', { max: money(remaining) })
  return ''
}

const totalCredit = computed(() =>
  lines.value.reduce((sum, l) => {
    if (!chosen.value[l.line_id]) return sum
    const kr = parseKr(amounts.value[l.line_id] ?? '')
    return sum + (kr ?? 0)
  }, 0),
)

const problem = computed(() => {
  if (!lines.value.some((l) => chosen.value[l.line_id])) return t('admin.creditNote.errors.noLines')
  for (const l of lines.value) {
    const p = lineProblem(l.line_id, l.remaining)
    if (p) return p
  }
  if (data.value && totalCredit.value > data.value.remaining + 1e-9) {
    return t('admin.creditNote.errors.totalTooHigh', { max: money(data.value.remaining) })
  }
  if (!reason.value.trim()) return t('admin.creditNote.errors.reasonRequired')
  if (reason.value.trim().length > MAX_REASON) return t('admin.creditNote.errors.reasonTooLong', { max: MAX_REASON })
  return ''
})

function close() {
  emit('update:open', false)
}

async function submit() {
  submitted.value = true
  errorText.value = ''
  if (problem.value || submitting.value) return
  submitting.value = true
  try {
    const res = await totpAwareFetch(`/api/v1/admin/financials/invoices/${props.invoiceId}/credit-note`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        lines: lines.value
          .filter((l) => chosen.value[l.line_id])
          .map((l) => ({ line_id: l.line_id, amount: parseKr(amounts.value[l.line_id] ?? '') })),
        reason: reason.value.trim(),
        send_email: sendEmail.value,
      }),
    })
    const body = await res.json().catch(() => null)
    if (!res.ok) {
      const code = body?.code as string | undefined
      errorText.value = code
        ? t(`admin.creditNote.errors.${code}`, body?.error ?? '')
        : `${res.status} ${body?.error ?? ''}`
      return
    }
    emit('issued', body as Issued)
    close()
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <Modal
    :open="open"
    size="lg"
    full-screen-on-mobile
    :title="t('admin.creditNote.title', { number: invoiceNumber })"
    @update:open="(v: boolean) => emit('update:open', v)"
  >
    <div data-testid="credit-note-dialog">
      <p v-if="loading" class="text-sm text-gray-500">{{ t('common.loading') }}…</p>
      <p v-else-if="loadFailed || !data" class="rounded-md bg-red-50 px-3 py-2 text-sm text-red-800" role="alert">
        {{ t('admin.creditNote.loadFailed') }}
      </p>
      <p
        v-else-if="data.refusal_code"
        class="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900"
        role="note"
        data-testid="credit-note-refusal"
      >
        {{ t(`admin.creditNote.errors.${data.refusal_code}`, data.refusal ?? '') }}
      </p>

      <form v-else class="space-y-4" novalidate @submit.prevent="submit">
        <p class="text-sm text-gray-600" data-testid="credit-note-summary">
          {{ t('admin.creditNote.summary', { total: money(data.total), remaining: money(data.remaining) }) }}
        </p>
        <p class="rounded-md bg-sky-50 px-3 py-2 text-sm text-sky-900" data-testid="credit-note-outcome">
          {{ data.paid ? t('admin.creditNote.outcomePaid') : t('admin.creditNote.outcomeOpen') }}
        </p>

        <fieldset class="space-y-3">
          <legend class="text-sm font-medium text-gray-700">{{ t('admin.creditNote.lines') }}</legend>
          <div
            v-for="l in lines"
            :key="l.line_id"
            class="rounded-md border border-gray-200 p-3"
            data-testid="credit-note-line"
          >
            <label class="flex min-h-11 cursor-pointer items-start gap-3">
              <input
                v-model="chosen[l.line_id]"
                type="checkbox"
                class="mt-1 h-5 w-5 shrink-0 rounded border-gray-300 accent-brand-600"
                :disabled="l.remaining <= 0"
              />
              <span class="min-w-0 flex-1">
                <span class="block text-sm font-medium text-gray-900">{{ l.description }}</span>
                <span v-if="l.sub_description" class="block text-xs text-gray-500">{{ l.sub_description }}</span>
                <span class="block text-xs text-gray-600">
                  {{ t('admin.creditNote.lineLeft', { amount: money(l.amount), remaining: money(l.remaining) }) }}
                </span>
              </span>
            </label>
            <div v-if="chosen[l.line_id]" class="mt-2 sm:pl-8">
              <label class="block text-xs font-medium text-gray-700" :for="`credit-amount-${l.line_id}`">
                {{ t('admin.creditNote.amount') }}
              </label>
              <input
                :id="`credit-amount-${l.line_id}`"
                v-model="amounts[l.line_id]"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm tabular-nums sm:w-48"
                :placeholder="l.remaining.toFixed(2)"
                data-testid="credit-note-amount"
              />
              <p v-if="submitted && lineProblem(l.line_id, l.remaining)" class="mt-1 text-xs text-red-700">
                {{ lineProblem(l.line_id, l.remaining) }}
              </p>
            </div>
          </div>
        </fieldset>

        <div>
          <label class="block text-sm font-medium text-gray-700" for="credit-note-reason">{{ t('admin.creditNote.reason') }}</label>
          <textarea
            id="credit-note-reason"
            v-model="reason"
            rows="2"
            :maxlength="MAX_REASON"
            class="mt-1 block w-full rounded-md border border-gray-300 px-3 py-2 text-sm"
            :placeholder="t('admin.creditNote.reasonPlaceholder')"
            data-testid="credit-note-reason"
          />
          <p class="mt-1 text-xs text-gray-500">{{ t('admin.creditNote.reasonHint') }}</p>
        </div>

        <label class="flex min-h-11 cursor-pointer items-center gap-3 text-sm text-gray-700">
          <input v-model="sendEmail" type="checkbox" class="h-5 w-5 rounded border-gray-300 accent-brand-600" />
          {{ t('admin.creditNote.sendEmail') }}
        </label>

        <p class="text-sm font-semibold text-gray-900" data-testid="credit-note-total">
          {{ t('admin.creditNote.total', { amount: money(totalCredit) }) }}
        </p>

        <p v-if="submitted && problem" class="rounded-md bg-red-50 px-3 py-2 text-sm text-red-800" role="alert">{{ problem }}</p>
        <p v-if="errorText" class="rounded-md bg-red-50 px-3 py-2 text-sm text-red-800" role="alert" data-testid="credit-note-error">
          {{ errorText }}
        </p>

        <div class="flex flex-col-reverse gap-2 border-t border-gray-100 pt-3 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="min-h-11 rounded-md border border-gray-300 bg-white px-4 text-sm font-semibold text-gray-700 hover:bg-gray-50"
            @click="close"
          >
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            :disabled="submitting"
            class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50"
            data-testid="credit-note-submit"
          >
            {{ submitting ? t('common.loading') : t('admin.creditNote.submit') }}
          </button>
        </div>
      </form>
    </div>
  </Modal>
</template>
