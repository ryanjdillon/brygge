<script setup lang="ts">
// The KID fallback (BRY-689): until the club's account has an OCR (KID)
// agreement, banks that check a KID against the receiving account reject it.
// Shown as a prominent box wherever a payer sees a KID, telling them to pay
// with "Faktura NN" in the message field instead, which the bank cascade
// matches. Without a number it explains the pattern for a list of fakturas.
import { AlertTriangle } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ invoiceNumber?: number | null }>()
const { t } = useI18n()
</script>

<template>
  <div
    class="flex gap-3 rounded-lg border-2 border-amber-500 bg-amber-50 p-4 text-amber-950"
    role="note"
    data-testid="kid-warning"
  >
    <AlertTriangle
      class="mt-0.5 h-5 w-5 flex-none text-amber-600"
      aria-hidden="true"
    />
    <div class="min-w-0 space-y-1">
      <p class="text-base font-semibold">{{ t('pay.kidWarningTitle') }}</p>
      <p class="text-sm">
        {{
          props.invoiceNumber
            ? t('pay.kidWarningText', { number: props.invoiceNumber })
            : t('pay.kidWarningTextGeneric')
        }}
      </p>
    </div>
  </div>
</template>
