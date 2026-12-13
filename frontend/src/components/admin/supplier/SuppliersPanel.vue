<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AccountSelect from '@/components/ui/AccountSelect.vue'
import { useFreshTotp } from '@/composables/useFreshTotp'
import type { Account } from '@/composables/useAccounting'
import { useSupplierInvoices, supplierInvoiceErrorKey, type Supplier } from '@/composables/useSupplierInvoices'

// The club's suppliers and the expense account each one books to (BRY-730).
// A confirmed invoice books to its supplier's account, so a change takes
// the step-up on the click. Each supplier also has its creditor account
// numbers and a name match, which link Tildel's outgoing rows to it
// (BRY-762).
const props = defineProps<{
  suppliers: Supplier[]
  accounts: Account[]
  canEdit: boolean
}>()
const emit = defineEmits<{ (e: 'changed'): void }>()
const { t } = useI18n()
const { ensureFreshTotp } = useFreshTotp()
const api = useSupplierInvoices()

const accountOf = ref<Record<string, string>>({})
const bankAccountsOf = ref<Record<string, string>>({})
const matchOf = ref<Record<string, string>>({})
watch(
  () => props.suppliers,
  (list) => {
    // A supplier with no account yet starts with the parser's suggestion;
    // it counts only once the treasurer saves it.
    accountOf.value = Object.fromEntries(list.map((s) => [s.id, s.account_code || s.suggested_account]))
    bankAccountsOf.value = Object.fromEntries(list.map((s) => [s.id, (s.bank_accounts ?? []).join(', ')]))
    matchOf.value = Object.fromEntries(list.map((s) => [s.id, s.counterpart_match ?? '']))
  },
  { immediate: true },
)

// Account numbers are typed separated by commas, spaces between groups of
// digits are kept: the server keeps the digits only.
function parseBankAccounts(text: string): string[] {
  return text
    .split(/[,;\n]+/)
    .map((a) => a.trim())
    .filter((a) => a !== '')
}
function sameList(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i])
}
function changed(s: Supplier): boolean {
  return (
    (accountOf.value[s.id] ?? '') !== s.account_code ||
    !sameList(parseBankAccounts(bankAccountsOf.value[s.id] ?? ''), s.bank_accounts ?? []) ||
    (matchOf.value[s.id] ?? '').trim() !== (s.counterpart_match ?? '')
  )
}
const newName = ref('')
const newAccount = ref('')
const error = ref('')
const busy = ref(false)

async function run(fn: () => Promise<unknown>) {
  if (busy.value) return
  if (!(await ensureFreshTotp())) return
  busy.value = true
  error.value = ''
  try {
    await fn()
    emit('changed')
  } catch (e) {
    error.value = t(supplierInvoiceErrorKey(e))
  } finally {
    busy.value = false
  }
}

function save(s: Supplier) {
  return run(() =>
    api.updateSupplier(s.id, {
      name: s.name,
      account_code: accountOf.value[s.id] ?? '',
      bank_accounts: parseBankAccounts(bankAccountsOf.value[s.id] ?? ''),
      counterpart_match: (matchOf.value[s.id] ?? '').trim(),
    }),
  )
}

function add() {
  const name = newName.value.trim()
  if (!name) return
  return run(async () => {
    await api.createSupplier({ name, account_code: newAccount.value })
    newName.value = ''
    newAccount.value = ''
  })
}
</script>

<template>
  <section class="space-y-3 rounded-lg border border-gray-200 bg-white p-4" data-testid="suppliers-panel">
    <h2 class="text-base font-semibold text-gray-900">
      {{ t('admin.supplierInvoices.suppliersTitle') }}
    </h2>
    <p class="text-sm text-gray-600">
      {{ t('admin.supplierInvoices.suppliersHint') }}
    </p>
    <p class="text-sm text-gray-600">
      {{ t('admin.supplierInvoices.supplierLinkHint') }}
    </p>
    <ul class="space-y-3">
      <li
        v-for="s in suppliers"
        :key="s.id"
        class="space-y-2 border-t border-gray-100 pt-3 first:border-0 first:pt-0"
        :data-testid="`supplier-${s.id}`"
      >
        <div class="grid grid-cols-1 items-end gap-2 md:grid-cols-[1fr_2fr_auto]">
          <div class="text-sm">
            <p class="font-medium text-gray-900">{{ s.name }}</p>
            <p class="text-gray-600">
              {{ t('admin.supplierInvoices.invoiceCount', { count: s.invoice_count }, s.invoice_count) }}
              <template v-if="!s.account_code">
                ·
                <span class="text-amber-800">{{ t('admin.supplierInvoices.noAccount') }}</span>
              </template>
            </p>
            <p v-if="!s.account_code && s.suggested_account" class="text-amber-800" :data-testid="`suggested-${s.id}`">
              {{ t('admin.supplierInvoices.suggestedAccount', { code: s.suggested_account }) }}
            </p>
          </div>
          <fieldset :disabled="!canEdit || busy">
            <AccountSelect
              v-model="accountOf[s.id]"
              :options="accounts"
              :placeholder="t('admin.supplierInvoices.pickAccount')"
            />
          </fieldset>
          <button
            v-if="canEdit"
            type="button"
            class="min-h-11 rounded-md border border-gray-300 px-4 text-sm disabled:opacity-50"
            :disabled="busy || !changed(s)"
            :data-testid="`save-supplier-${s.id}`"
            @click="save(s)"
          >
            {{ t('common.save') }}
          </button>
        </div>
        <fieldset :disabled="!canEdit || busy" class="grid grid-cols-1 gap-2 md:grid-cols-2">
          <label class="block text-xs font-medium text-gray-700">
            {{ t('admin.supplierInvoices.bankAccounts') }}
            <input
              v-model="bankAccountsOf[s.id]"
              type="text"
              inputmode="numeric"
              autocomplete="off"
              :placeholder="t('admin.supplierInvoices.bankAccountsPlaceholder')"
              class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              :data-testid="`bank-accounts-${s.id}`"
            />
          </label>
          <label class="block text-xs font-medium text-gray-700">
            {{ t('admin.supplierInvoices.counterpartMatch') }}
            <input
              v-model="matchOf[s.id]"
              type="text"
              maxlength="100"
              autocomplete="off"
              class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
              :data-testid="`counterpart-match-${s.id}`"
            />
          </label>
        </fieldset>
      </li>
    </ul>
    <form v-if="canEdit" class="grid grid-cols-1 items-end gap-2 md:grid-cols-[1fr_2fr_auto]" @submit.prevent="add">
      <label class="block text-sm font-medium text-gray-700">
        {{ t('admin.supplierInvoices.newSupplier') }}
        <input
          v-model="newName"
          type="text"
          maxlength="100"
          class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          data-testid="new-supplier-name"
        />
      </label>
      <AccountSelect v-model="newAccount" :options="accounts" :placeholder="t('admin.supplierInvoices.pickAccount')" />
      <button
        type="submit"
        :disabled="busy || !newName.trim()"
        class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white disabled:opacity-50"
      >
        {{ t('admin.supplierInvoices.addSupplier') }}
      </button>
    </form>
    <p v-if="error" role="alert" class="text-sm text-red-700">{{ error }}</p>
  </section>
</template>
