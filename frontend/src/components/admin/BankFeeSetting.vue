<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useFreshTotp } from '@/composables/useFreshTotp'

// The bank fee rule of the automatic booking run (BRY-764): a switch, the
// pattern the bank's fee text matches (a regular expression the server
// checks) and the largest amount it books, saved together in their own box.
// Save asks for a fresh TOTP at click time, then PATCHes only these three
// fields of /admin/settings/site. The page mounts it only once the settings
// have loaded, so a failed load can never save the defaults over the stored
// values. A refused save keeps what the person typed and shows why in the
// box; another failure is also emitted for the page's banner.
const props = defineProps<{
  enabled: boolean
  pattern: string
  maxAmount: number
}>()
const emit = defineEmits<{
  error: [message: string | null]
  saved: [value: { enabled: boolean; pattern: string; maxAmount: number }]
}>()

const MAX_CAP_KR = 1000

const { t } = useI18n()
const { ensureFreshTotp, totpAwareFetch } = useFreshTotp()

const enabled = ref(props.enabled)
const pattern = ref(props.pattern)
const maxAmount = ref(String(props.maxAmount))
const saving = ref(false)
const saved = ref(false)
const saveError = ref<string | null>(null)

// Rounded to øre, as the server stores it, so 0.001 is refused here.
const capValue = computed(() => Math.round(Number(maxAmount.value.trim().replace(',', '.')) * 100) / 100)
const valid = computed(
  () =>
    pattern.value.trim() !== '' &&
    maxAmount.value.trim() !== '' &&
    Number.isFinite(capValue.value) &&
    capValue.value >= 0.01 &&
    capValue.value <= MAX_CAP_KR,
)

function edited() {
  saved.value = false
  saveError.value = null
}

async function save() {
  if (saving.value) return
  if (!valid.value) {
    saveError.value = t('admin.economySettings.bankFeeInvalid', { max: MAX_CAP_KR })
    return
  }
  // Busy before the step-up, so a second click cannot start a second save.
  saving.value = true
  saved.value = false
  saveError.value = null
  try {
    if (!(await ensureFreshTotp())) return
    emit('error', null)
    const body = { enabled: enabled.value, pattern: pattern.value.trim(), maxAmount: capValue.value }
    const res = await totpAwareFetch('/api/v1/admin/settings/site', {
      method: 'PATCH',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        bank_fee_auto_book: body.enabled,
        bank_fee_pattern: body.pattern,
        bank_fee_max_amount: body.maxAmount,
      }),
    })
    if (!res.ok) {
      const txt = await res.text().catch(() => '')
      if (res.status === 400 && errorCode(txt) === 'invalid_bank_fee_settings') {
        saveError.value = t('admin.economySettings.bankFeeInvalid', { max: MAX_CAP_KR })
        return
      }
      throw new Error(`${res.status} ${txt}`)
    }
    pattern.value = body.pattern
    saved.value = true
    emit('saved', body)
  } catch (e) {
    saveError.value = (e as Error).message
    emit('error', saveError.value)
  } finally {
    saving.value = false
  }
}

function errorCode(body: string): string {
  try {
    const code = JSON.parse(body)?.code
    return typeof code === 'string' ? code : ''
  } catch {
    return ''
  }
}
</script>

<template>
  <fieldset class="rounded-md border border-slate-200 bg-slate-50 p-3 space-y-3">
    <legend class="px-1 text-xs font-semibold text-slate-700">{{ t('admin.economySettings.bankFeeLabel') }}</legend>
    <label class="flex min-h-[44px] items-center gap-2 text-sm text-slate-700">
      <input
        v-model="enabled"
        type="checkbox"
        class="h-5 w-5"
        data-testid="bank-fee-enabled"
        aria-describedby="bank-fee-hint"
        @change="edited"
      />
      {{ t('admin.economySettings.bankFeeAutoBook') }}
    </label>
    <div class="flex flex-col gap-3 md:flex-row md:flex-wrap md:items-end">
      <label class="flex flex-col gap-1 text-xs text-slate-700">
        {{ t('admin.economySettings.bankFeePattern') }}
        <input
          v-model="pattern"
          maxlength="200"
          spellcheck="false"
          autocomplete="off"
          data-testid="bank-fee-pattern"
          :aria-invalid="saveError ? 'true' : undefined"
          :aria-describedby="saveError ? 'bank-fee-hint bank-fee-error' : 'bank-fee-hint'"
          class="min-h-[44px] w-full rounded-md border border-slate-300 bg-white px-3 py-2 font-mono text-sm text-gray-900 focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500 md:w-56"
          @input="edited"
        />
      </label>
      <label class="flex flex-col gap-1 text-xs text-slate-700">
        {{ t('admin.economySettings.bankFeeMaxAmount') }}
        <input
          v-model="maxAmount"
          inputmode="decimal"
          data-testid="bank-fee-max-amount"
          :aria-invalid="saveError ? 'true' : undefined"
          :aria-describedby="saveError ? 'bank-fee-hint bank-fee-error' : 'bank-fee-hint'"
          class="min-h-[44px] w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm text-gray-900 focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500 md:w-32"
          @input="edited"
        />
      </label>
      <div class="flex items-center gap-3">
        <button
          type="button"
          class="min-h-[44px] rounded-md bg-brand-600 px-4 py-2 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50"
          :disabled="saving"
          data-testid="bank-fee-save"
          @click="save"
        >
          {{ t('common.save') }}
        </button>
        <span v-if="saved" role="status" class="text-sm font-medium text-green-600">{{ t('common.saved') }}</span>
      </div>
    </div>
    <p id="bank-fee-hint" class="text-xs text-slate-500">{{ t('admin.economySettings.bankFeeHint') }}</p>
    <p v-if="saveError" id="bank-fee-error" role="alert" class="rounded-md bg-red-50 px-3 py-2 text-sm text-red-700">
      {{ saveError }}
    </p>
  </fieldset>
</template>
