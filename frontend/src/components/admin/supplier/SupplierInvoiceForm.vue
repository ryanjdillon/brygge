<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Modal from '@/components/ui/Modal.vue'
import AccountSelect from '@/components/ui/AccountSelect.vue'
import type { Account } from '@/composables/useAccounting'
import { parseAmount, parseKWh } from '@/composables/usePower'
import {
  useSupplierInvoices,
  supplierInvoiceErrorKey,
  type Supplier,
  type SupplierInvoice,
} from '@/composables/useSupplierInvoices'

// Manual entry of a supplier invoice's fields (BRY-730): the parser found
// nothing or missed a field. The PDF opens beside it. The caller asked for
// the step-up before opening; the save replays through the typed client if
// the window lapsed.
const props = defineProps<{
  invoice: SupplierInvoice
  suppliers: Supplier[]
  accounts: Account[]
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'saved'): void; (e: 'supplierCreated'): void }>()
const { t } = useI18n()
const api = useSupplierInvoices()

const inv = props.invoice

// A supplier that is not in the list yet is added here, with its expense
// account, and chosen for this invoice (the list reloads behind).
const supplierList = ref<Supplier[]>([...props.suppliers])
const adding = ref(false)
const newName = ref('')
const newAccount = ref('')
const addError = ref('')

async function addSupplier() {
  const name = newName.value.trim()
  if (!name) return
  addError.value = ''
  try {
    const s = await api.createSupplier({ name, account_code: newAccount.value })
    supplierList.value = [...supplierList.value, s]
    supplierId.value = s.id
    adding.value = false
    newName.value = ''
    newAccount.value = ''
    emit('supplierCreated')
  } catch (e) {
    addError.value = t(supplierInvoiceErrorKey(e))
  }
}
const supplierId = ref(inv.supplier_id ?? '')
const number = ref(inv.invoice_number)
const invoiceDate = ref(inv.invoice_date ?? '')
const dueDate = ref(inv.due_date ?? '')
const periodFrom = ref(inv.period_from ?? '')
const periodTo = ref(inv.period_to ?? '')
const amountText = ref(inv.amount != null ? String(inv.amount).replace('.', ',') : '')
const kid = ref(inv.kid)
const kwhText = ref(inv.kwh != null ? String(inv.kwh).replace('.', ',') : '')
const error = ref('')
const saving = ref(false)

async function openPdf() {
  try {
    window.open(await api.pdfUrl(inv.id), '_blank', 'noopener')
  } catch (e) {
    error.value = t(supplierInvoiceErrorKey(e))
  }
}

async function save() {
  if (saving.value) return
  error.value = ''
  const amount = amountText.value.trim() === '' ? null : parseAmount(amountText.value)
  if (amount === null && amountText.value.trim() !== '') {
    error.value = t('admin.supplierInvoices.errors.invalid_amount')
    return
  }
  const kwh = kwhText.value.trim() === '' ? null : parseKWh(kwhText.value)
  if (kwh === null && kwhText.value.trim() !== '') {
    error.value = t('admin.supplierInvoices.errors.invalid_kwh')
    return
  }
  saving.value = true
  try {
    await api.update(inv.id, {
      supplier_id: supplierId.value,
      invoice_number: number.value,
      invoice_date: invoiceDate.value,
      due_date: dueDate.value,
      period_from: periodFrom.value,
      period_to: periodTo.value,
      amount: amount === 0 ? null : amount,
      kid: kid.value,
      kwh,
    })
    emit('saved')
  } catch (e) {
    error.value = t(supplierInvoiceErrorKey(e))
  } finally {
    saving.value = false
  }
}

const input = 'mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm'
</script>

<template>
  <Modal
    :open="true"
    :title="t('admin.supplierInvoices.editTitle')"
    size="lg"
    full-screen-on-mobile
    @update:open="(v: boolean) => !v && emit('close')"
  >
    <form class="space-y-4" data-testid="supplier-invoice-form" @submit.prevent="save">
      <p class="text-sm text-gray-600">
        {{ inv.pdf_filename }}
        <button type="button" class="ml-2 min-h-11 text-brand-700 underline" @click="openPdf">
          {{ t('admin.supplierInvoices.openPdf') }}
        </button>
      </p>
      <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
        <label class="block text-sm font-medium text-gray-700 md:col-span-2">
          {{ t('admin.supplierInvoices.field.supplier') }}
          <select v-model="supplierId" :class="input" data-testid="field-supplier">
            <option value="">
              {{ t('admin.supplierInvoices.noSupplier') }}
            </option>
            <option v-for="s in supplierList" :key="s.id" :value="s.id">
              {{ s.name }}
            </option>
          </select>
        </label>
        <div class="md:col-span-2">
          <button
            v-if="!adding"
            type="button"
            class="min-h-11 text-sm text-brand-700 underline"
            data-testid="add-supplier-inline"
            @click="adding = true"
          >
            {{ t('admin.supplierInvoices.newSupplierInline') }}
          </button>
          <div v-else class="space-y-2 rounded-md border border-gray-200 p-3" data-testid="new-supplier-inline">
            <label class="block text-sm font-medium text-gray-700">
              {{ t('admin.supplierInvoices.newSupplier') }}
              <input
                v-model="newName"
                type="text"
                maxlength="100"
                :class="input"
                data-testid="new-supplier-inline-name"
              />
            </label>
            <AccountSelect
              v-model="newAccount"
              :options="accounts"
              :placeholder="t('admin.supplierInvoices.pickAccount')"
            />
            <p v-if="addError" role="alert" class="text-sm text-red-700">{{ addError }}</p>
            <div class="flex flex-wrap gap-2">
              <button
                type="button"
                class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white disabled:opacity-50"
                :disabled="!newName.trim()"
                data-testid="new-supplier-inline-add"
                @click="addSupplier"
              >
                {{ t('admin.supplierInvoices.addSupplier') }}
              </button>
              <button
                type="button"
                class="min-h-11 rounded-md border border-gray-300 px-4 text-sm"
                @click="adding = false"
              >
                {{ t('common.cancel') }}
              </button>
            </div>
          </div>
        </div>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.invoice_number') }}
          <input v-model="number" type="text" maxlength="40" :class="input" data-testid="field-number" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.amount') }}
          <input v-model="amountText" type="text" inputmode="decimal" :class="input" data-testid="field-amount" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.invoice_date') }}
          <input v-model="invoiceDate" type="date" :class="input" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.due_date') }}
          <input v-model="dueDate" type="date" :class="input" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.period_from') }}
          <input v-model="periodFrom" type="date" :class="input" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('admin.supplierInvoices.field.period_to') }}
          <input v-model="periodTo" type="date" :class="input" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          KID
          <input v-model="kid" type="text" inputmode="numeric" maxlength="30" :class="input" />
        </label>
        <label class="block text-sm font-medium text-gray-700">
          kWh
          <input v-model="kwhText" type="text" inputmode="decimal" :class="input" />
        </label>
      </div>
      <p v-if="error" role="alert" class="text-sm text-red-700">{{ error }}</p>
      <div class="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
        <button type="button" class="min-h-11 rounded-md border border-gray-300 px-4 text-sm" @click="emit('close')">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          :disabled="saving"
          class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white disabled:opacity-50"
          data-testid="field-save"
        >
          {{ t('common.save') }}
        </button>
      </div>
    </form>
  </Modal>
</template>
