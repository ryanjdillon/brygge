<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { FileText, Upload } from 'lucide-vue-next'
import { useCan } from '@/composables/useCan'
import { useFreshTotp } from '@/composables/useFreshTotp'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/stores/confirm'
import { useAccountsList } from '@/composables/useAccounting'
import { formatKr, formatKWh, formatDateNo } from '@/composables/usePower'
import {
  useSupplierInvoices,
  supplierInvoiceErrorKey,
  uploadBatches,
  type Supplier,
  type SupplierInvoice,
  type SupplierInvoiceProposal,
  type SupplierInvoiceStatus,
  type SupplierInvoiceUploadResult,
  type SupplierInvoiceConfirmOutcome,
} from '@/composables/useSupplierInvoices'
import SupplierInvoiceForm from './SupplierInvoiceForm.vue'
import SuppliersPanel from './SuppliersPanel.vue'

// Inngående fakturaer (BRY-731): upload supplier PDFs in a batch, fill in
// what the parser did not find, confirm the proposed bank rows, and Brygge
// books each one through the Tildel path with the PDF attached. Every write
// is behind the accounting moneyGate, so each button asks for the step-up on
// the click (ensureFreshTotp) first. Nothing books without a confirm.
const { t } = useI18n()
const toast = useToast()
const confirm = useConfirm()
const { can } = useCan()
const { ensureFreshTotp } = useFreshTotp()
const canEdit = can('money')
const api = useSupplierInvoices()
const { data: accounts } = useAccountsList()
const expenseAccounts = computed(() =>
  (accounts.value ?? []).filter((a) => a.is_active && a.account_type === 'expense'),
)

const loading = ref(true)
const loadFailed = ref(false)
const busy = ref(false)
const invoices = ref<SupplierInvoice[]>([])
const suppliers = ref<Supplier[]>([])
const proposals = ref<SupplierInvoiceProposal[]>([])
const statusFilter = ref<SupplierInvoiceStatus | ''>('')
const picked = ref<string[]>([])
const editing = ref<SupplierInvoice | null>(null)

const STATUSES: SupplierInvoiceStatus[] = ['incomplete', 'unmatched', 'reference', 'booked']

const shown = computed(() =>
  statusFilter.value ? invoices.value.filter((i) => i.status === statusFilter.value) : invoices.value,
)
const counts = computed(() => {
  const c: Record<string, number> = {}
  for (const i of invoices.value) c[i.status] = (c[i.status] ?? 0) + 1
  return c
})
const matched = computed(() => proposals.value.filter((p) => p.row))
const unmatched = computed(() => proposals.value.filter((p) => !p.row))
const pickedProposals = computed(() => matched.value.filter((p) => picked.value.includes(p.invoice.id)))
// Suppliers of the ticked invoices that have no expense account yet: the
// confirm would refuse them, so the button says so instead.
const missingAccount = computed(() => {
  const names = new Set<string>()
  for (const p of pickedProposals.value) {
    const s = suppliers.value.find((x) => x.id === p.invoice.supplier_id)
    if (!s || !s.account_code) names.add(p.invoice.supplier_name)
  }
  return [...names]
})
async function reloadSuppliers() {
  try {
    suppliers.value = await api.suppliers()
  } catch {
    // The panel shows the old list until the next load.
  }
}
const pickedTotal = computed(() => pickedProposals.value.reduce((s, p) => s + (p.invoice.amount ?? 0), 0))

async function load() {
  loadFailed.value = false
  try {
    const [list, sups, props] = await Promise.all([api.list(), api.suppliers(), api.matches()])
    invoices.value = list
    suppliers.value = sups
    proposals.value = props
    // A clear proposal is ticked; an ambiguous one waits for a person.
    picked.value = props.filter((p) => p.row && !p.ambiguous).map((p) => p.invoice.id)
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

onMounted(load)

// ── Upload ─────────────────────────────────────────────
const files = ref<File[]>([])
const dragging = ref(false)
const uploadResults = ref<SupplierInvoiceUploadResult[]>([])
const uploadError = ref('')

function addFiles(list: FileList | null | undefined) {
  if (!list) return
  files.value = [
    ...files.value,
    ...Array.from(list).filter((f) => f.type === 'application/pdf' || f.name.toLowerCase().endsWith('.pdf')),
  ]
}

function onDrop(e: DragEvent) {
  dragging.value = false
  addFiles(e.dataTransfer?.files)
}

const uploadSummary = computed(() => {
  const r = uploadResults.value
  return {
    created: r.filter((x) => x.status === 'created').length,
    parsed: r.filter((x) => x.status === 'created' && x.invoice?.parse_source === 'parsed').length,
    duplicate: r.filter((x) => x.status === 'duplicate').length,
    refused: r.filter((x) => x.status === 'refused'),
  }
})

async function upload() {
  if (busy.value || files.value.length === 0) return
  if (!(await ensureFreshTotp())) return
  busy.value = true
  uploadError.value = ''
  uploadResults.value = []
  try {
    for (const batch of uploadBatches(files.value)) {
      uploadResults.value = [...uploadResults.value, ...(await api.upload(batch))]
    }
    files.value = []
  } catch (e) {
    uploadError.value = t(supplierInvoiceErrorKey(e))
  } finally {
    busy.value = false
    await load()
  }
}

// ── Confirm matches ────────────────────────────────────
const confirmResults = ref<SupplierInvoiceConfirmOutcome[]>([])

function togglePick(id: string, on: boolean) {
  picked.value = on ? [...picked.value, id] : picked.value.filter((x) => x !== id)
}

async function bookPicked() {
  if (busy.value || pickedProposals.value.length === 0) return
  if (!(await ensureFreshTotp())) return
  const ok = await confirm({
    title: t('admin.supplierInvoices.confirmTitle'),
    body: t('admin.supplierInvoices.confirmBody', {
      count: pickedProposals.value.length,
      total: formatKr(pickedTotal.value),
    }),
    confirmLabel: t('admin.supplierInvoices.bookPicked', {
      count: pickedProposals.value.length,
    }),
  })
  if (!ok) return
  busy.value = true
  confirmResults.value = []
  try {
    const res = await api.confirm(
      pickedProposals.value.map((p) => ({
        invoice_id: p.invoice.id,
        bank_row_id: p.row!.id,
      })),
    )
    confirmResults.value = res
    const done = res.filter((r) => r.status !== 'refused').length
    if (done) toast.success(t('admin.supplierInvoices.booked', { count: done }, done))
  } catch (e) {
    toast.error(t(supplierInvoiceErrorKey(e)))
  } finally {
    busy.value = false
    await load()
  }
}

const refusedConfirms = computed(() => confirmResults.value.filter((r) => r.status === 'refused'))
const voucherFailed = computed(() => confirmResults.value.filter((r) => r.voucher === 'failed'))

function invoiceLabel(id: string): string {
  const inv = invoices.value.find((i) => i.id === id)
  return inv ? `${inv.supplier_name || inv.pdf_filename} ${inv.invoice_number}`.trim() : id
}

// ── Rows ───────────────────────────────────────────────
async function openPdf(inv: SupplierInvoice) {
  try {
    window.open(await api.pdfUrl(inv.id), '_blank', 'noopener')
  } catch (e) {
    toast.error(t(supplierInvoiceErrorKey(e)))
  }
}

async function edit(inv: SupplierInvoice) {
  if (!(await ensureFreshTotp())) return
  editing.value = inv
}

async function onSaved() {
  editing.value = null
  await load()
}

async function remove(inv: SupplierInvoice) {
  if (busy.value) return
  if (!(await ensureFreshTotp())) return
  const ok = await confirm({
    title: t('admin.supplierInvoices.deleteTitle'),
    body: t('admin.supplierInvoices.deleteBody', { name: inv.pdf_filename }),
    tone: 'danger',
  })
  if (!ok) return
  busy.value = true
  try {
    await api.remove(inv.id)
    await load()
  } catch (e) {
    toast.error(t(supplierInvoiceErrorKey(e)))
  } finally {
    busy.value = false
  }
}

const statusClass: Record<string, string> = {
  incomplete: 'bg-amber-100 text-amber-900',
  unmatched: 'bg-sky-100 text-sky-900',
  reference: 'bg-gray-100 text-gray-700',
  booked: 'bg-green-100 text-green-900',
}

function amountText(v: number | null | undefined): string {
  return v == null ? '—' : `${formatKr(v)} kr`
}
</script>

<template>
  <div class="space-y-6" data-testid="supplier-invoices-tab">
    <p class="text-sm text-gray-600">{{ t('admin.supplierInvoices.intro') }}</p>

    <div v-if="loadFailed" role="alert" class="rounded-md bg-red-50 px-3 py-2 text-sm text-red-700">
      {{ t('admin.supplierInvoices.loadFailed') }}
      <button type="button" class="ml-2 min-h-11 underline" @click="load">
        {{ t('admin.supplierInvoices.retry') }}
      </button>
    </div>

    <!-- Upload -->
    <section
      v-if="canEdit"
      class="space-y-3 rounded-lg border border-gray-200 bg-white p-4"
      data-testid="supplier-upload"
    >
      <h2 class="text-base font-semibold text-gray-900">
        {{ t('admin.supplierInvoices.uploadTitle') }}
      </h2>
      <label
        class="flex min-h-24 cursor-pointer flex-col items-center justify-center gap-2 rounded-md border-2 border-dashed p-4 text-center text-sm"
        :class="dragging ? 'border-brand-500 bg-brand-50' : 'border-gray-300'"
        @dragover.prevent="dragging = true"
        @dragleave.prevent="dragging = false"
        @drop.prevent="onDrop"
      >
        <Upload class="h-6 w-6 text-gray-500" aria-hidden="true" />
        <span>{{ t('admin.supplierInvoices.dropHint') }}</span>
        <input
          type="file"
          accept="application/pdf,.pdf"
          multiple
          class="sr-only"
          data-testid="supplier-file-input"
          @change="addFiles(($event.target as HTMLInputElement).files)"
        />
      </label>
      <p v-if="files.length" class="text-sm text-gray-700">
        {{ t('admin.supplierInvoices.filesChosen', { count: files.length }, files.length) }}
      </p>
      <div class="flex flex-wrap gap-2">
        <button
          type="button"
          class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white disabled:opacity-50 sm:w-auto"
          :disabled="busy || files.length === 0"
          data-testid="supplier-upload-button"
          @click="upload"
        >
          {{ t('admin.supplierInvoices.upload') }}
        </button>
        <button
          v-if="files.length"
          type="button"
          class="min-h-11 w-full rounded-md border border-gray-300 px-4 text-sm sm:w-auto"
          :disabled="busy"
          @click="files = []"
        >
          {{ t('admin.supplierInvoices.clearFiles') }}
        </button>
      </div>
      <p v-if="uploadError" role="alert" class="text-sm text-red-700">
        {{ uploadError }}
      </p>
      <div v-if="uploadResults.length" role="status" class="space-y-1 text-sm" data-testid="supplier-upload-result">
        <p>
          {{
            t('admin.supplierInvoices.uploadResult', {
              created: uploadSummary.created,
              parsed: uploadSummary.parsed,
              duplicate: uploadSummary.duplicate,
            })
          }}
        </p>
        <ul v-if="uploadSummary.refused.length" class="list-inside list-disc text-red-700">
          <li v-for="r in uploadSummary.refused" :key="r.filename">
            {{ r.filename }}: {{ t(supplierInvoiceErrorKey(r.code)) }}
          </li>
        </ul>
      </div>
    </section>

    <!-- Matches -->
    <section class="space-y-3 rounded-lg border border-gray-200 bg-white p-4" data-testid="supplier-matches">
      <h2 class="text-base font-semibold text-gray-900">
        {{ t('admin.supplierInvoices.matchesTitle') }}
      </h2>
      <p v-if="!loading && proposals.length === 0" class="text-sm text-gray-600">
        {{ t('admin.supplierInvoices.noUnmatched') }}
      </p>
      <ul v-if="matched.length" class="space-y-2">
        <li v-for="p in matched" :key="p.invoice.id" class="rounded-md border border-gray-200 p-3">
          <label class="flex min-h-11 items-start gap-3 text-sm">
            <input
              v-if="canEdit"
              type="checkbox"
              class="mt-1 h-5 w-5 shrink-0"
              :checked="picked.includes(p.invoice.id)"
              :data-testid="`pick-${p.invoice.id}`"
              @change="togglePick(p.invoice.id, ($event.target as HTMLInputElement).checked)"
            />
            <span class="grid min-w-0 flex-1 grid-cols-1 gap-2 md:grid-cols-2">
              <span class="min-w-0">
                <span class="block font-medium text-gray-900">
                  {{ p.invoice.supplier_name }} {{ p.invoice.invoice_number }}
                </span>
                <span class="block text-gray-600">
                  {{
                    t('admin.supplierInvoices.due', {
                      date: formatDateNo(p.invoice.due_date),
                    })
                  }}
                  ·
                  {{ amountText(p.invoice.amount) }}
                </span>
              </span>
              <span class="min-w-0 text-gray-700">
                <span class="block">
                  {{ formatDateNo(p.row!.row_date) }} ·
                  {{ amountText(p.row!.amount) }}
                </span>
                <span class="block break-words text-gray-600">{{ p.row!.counterpart || p.row!.description }}</span>
                <span class="mt-1 flex flex-wrap gap-1 text-xs">
                  <span v-if="p.row!.kid_hit" class="rounded bg-green-100 px-1.5 py-0.5 text-green-900">
                    {{ t('admin.supplierInvoices.kidHit') }}
                  </span>
                  <span v-if="p.row!.number_hit" class="rounded bg-green-100 px-1.5 py-0.5 text-green-900">
                    {{ t('admin.supplierInvoices.numberHit') }}
                  </span>
                  <span v-if="p.row!.booked_entry_id" class="rounded bg-gray-100 px-1.5 py-0.5 text-gray-800">
                    {{
                      t('admin.supplierInvoices.alreadyBooked', {
                        number: p.row!.booked_entry_number,
                      })
                    }}
                  </span>
                  <span v-if="p.ambiguous" class="rounded bg-amber-100 px-1.5 py-0.5 text-amber-900">
                    {{ t('admin.supplierInvoices.ambiguous') }}
                  </span>
                </span>
              </span>
            </span>
          </label>
        </li>
      </ul>
      <p v-if="unmatched.length" class="text-sm text-gray-600">
        {{ t('admin.supplierInvoices.waitingForBank', { count: unmatched.length }, unmatched.length) }}
      </p>
      <button
        v-if="canEdit && matched.length"
        type="button"
        class="min-h-11 w-full rounded-md bg-brand-600 px-4 text-sm font-medium text-white disabled:opacity-50 sm:w-auto"
        :disabled="busy || pickedProposals.length === 0 || missingAccount.length > 0"
        :aria-describedby="missingAccount.length ? 'supplier-missing-account' : undefined"
        data-testid="supplier-book-button"
        @click="bookPicked"
      >
        {{
          t('admin.supplierInvoices.bookPicked', {
            count: pickedProposals.length,
          })
        }}
      </button>
      <p
        v-if="canEdit && missingAccount.length"
        id="supplier-missing-account"
        role="status"
        class="text-sm text-amber-800"
        data-testid="supplier-missing-account"
      >
        {{ t('admin.supplierInvoices.missingAccountBeforeBooking', { names: missingAccount.join(', ') }) }}
      </p>
      <ul v-if="refusedConfirms.length" role="alert" class="list-inside list-disc text-sm text-red-700">
        <li v-for="r in refusedConfirms" :key="r.invoice_id">
          {{ invoiceLabel(r.invoice_id) }}:
          {{ t(supplierInvoiceErrorKey(r.code)) }}
          <span v-if="r.code === 'booking_refused' && r.error"> ({{ r.error }})</span>
        </li>
      </ul>
      <ul v-if="voucherFailed.length" role="alert" class="list-inside list-disc text-sm text-amber-800">
        <li v-for="r in voucherFailed" :key="r.invoice_id">
          {{ invoiceLabel(r.invoice_id) }}:
          {{ t('admin.supplierInvoices.voucherFailed', { number: r.result?.entry_number }) }}
        </li>
      </ul>
    </section>

    <!-- Invoices -->
    <section class="space-y-3" data-testid="supplier-invoice-list">
      <h2 class="text-base font-semibold text-gray-900">
        {{ t('admin.supplierInvoices.listTitle') }}
      </h2>
      <div class="flex flex-wrap gap-2" role="group" :aria-label="t('admin.supplierInvoices.filter')">
        <button
          type="button"
          class="min-h-11 rounded-full border px-3 text-sm"
          :class="statusFilter === '' ? 'border-brand-600 bg-brand-50 text-brand-900' : 'border-gray-300'"
          :aria-pressed="statusFilter === ''"
          @click="statusFilter = ''"
        >
          {{ t('admin.supplierInvoices.all') }} ({{ invoices.length }})
        </button>
        <button
          v-for="s in STATUSES"
          :key="s"
          type="button"
          class="min-h-11 rounded-full border px-3 text-sm"
          :class="statusFilter === s ? 'border-brand-600 bg-brand-50 text-brand-900' : 'border-gray-300'"
          :aria-pressed="statusFilter === s"
          @click="statusFilter = s"
        >
          {{ t(`admin.supplierInvoices.status.${s}`) }} ({{ counts[s] ?? 0 }})
        </button>
      </div>
      <p v-if="!loading && shown.length === 0" class="text-sm text-gray-600">
        {{ t('admin.supplierInvoices.empty') }}
      </p>

      <!-- Cards below md -->
      <ul class="space-y-2 lg:hidden">
        <li v-for="inv in shown" :key="inv.id" class="rounded-lg border border-gray-200 bg-white p-3 text-sm">
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <p class="font-medium text-gray-900">
                {{ inv.supplier_name || inv.pdf_filename }}
              </p>
              <p class="text-gray-600">
                {{ inv.invoice_number || '—' }} ·
                {{ formatDateNo(inv.invoice_date) || '—' }}
              </p>
            </div>
            <span class="shrink-0 rounded px-2 py-0.5 text-xs" :class="statusClass[inv.status]">
              {{ t(`admin.supplierInvoices.status.${inv.status}`) }}
            </span>
          </div>
          <p class="mt-1 text-gray-700">
            {{ amountText(inv.amount) }}<template v-if="inv.kwh"> · {{ formatKWh(inv.kwh) }} kWh</template>
          </p>
          <p v-if="inv.parse_error" class="mt-1 text-amber-800" :data-testid="`parse-error-${inv.id}`">
            {{ t(`admin.supplierInvoices.parseError.${inv.parse_error}`) }}
          </p>
          <p v-if="inv.missing.length" class="mt-1 text-amber-800">
            {{ t('admin.supplierInvoices.missing') }}:
            {{ inv.missing.map((m) => t(`admin.supplierInvoices.field.${m}`)).join(', ') }}
          </p>
          <p v-if="inv.entry_number" class="mt-1 text-gray-600">
            {{ t('admin.supplierInvoices.bilag', { number: inv.entry_number }) }}
          </p>
          <div class="mt-2 flex flex-wrap gap-2">
            <button type="button" class="min-h-11 rounded-md border border-gray-300 px-3" @click="openPdf(inv)">
              <FileText class="inline h-4 w-4" aria-hidden="true" />
              {{ t('admin.supplierInvoices.pdf') }}
            </button>
            <template v-if="canEdit && inv.status !== 'booked'">
              <button type="button" class="min-h-11 rounded-md border border-gray-300 px-3" @click="edit(inv)">
                {{ t('common.edit') }}
              </button>
              <button
                type="button"
                class="min-h-11 rounded-md border border-red-300 px-3 text-red-700"
                @click="remove(inv)"
              >
                {{ t('common.delete') }}
              </button>
            </template>
          </div>
        </li>
      </ul>

      <!-- Table from md -->
      <div class="hidden overflow-x-auto rounded-lg border border-gray-200 bg-white lg:block">
        <table class="min-w-full text-sm">
          <thead class="bg-gray-50 text-left text-xs uppercase text-gray-600">
            <tr>
              <th class="px-3 py-2">
                {{ t('admin.supplierInvoices.field.supplier') }}
              </th>
              <th class="px-3 py-2">
                {{ t('admin.supplierInvoices.field.invoice_number') }}
              </th>
              <th class="px-3 py-2">
                {{ t('admin.supplierInvoices.field.invoice_date') }}
              </th>
              <th class="px-3 py-2">
                {{ t('admin.supplierInvoices.field.due_date') }}
              </th>
              <th class="px-3 py-2 text-right">
                {{ t('admin.supplierInvoices.field.amount') }}
              </th>
              <th class="px-3 py-2 text-right">kWh</th>
              <th class="px-3 py-2">
                {{ t('admin.supplierInvoices.statusLabel') }}
              </th>
              <th class="px-3 py-2"></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-gray-100">
            <tr v-for="inv in shown" :key="inv.id">
              <td class="px-3 py-2">
                {{ inv.supplier_name || inv.pdf_filename }}
                <span v-if="inv.parse_error" class="block text-xs text-amber-800">
                  {{ t(`admin.supplierInvoices.parseError.${inv.parse_error}`) }}
                </span>
              </td>
              <td class="px-3 py-2">{{ inv.invoice_number || '—' }}</td>
              <td class="px-3 py-2">
                {{ formatDateNo(inv.invoice_date) || '—' }}
              </td>
              <td class="px-3 py-2">{{ formatDateNo(inv.due_date) || '—' }}</td>
              <td class="px-3 py-2 text-right">{{ amountText(inv.amount) }}</td>
              <td class="px-3 py-2 text-right">{{ inv.kwh != null ? formatKWh(inv.kwh) : '' }}</td>
              <td class="px-3 py-2">
                <span class="rounded px-2 py-0.5 text-xs" :class="statusClass[inv.status]">
                  {{ t(`admin.supplierInvoices.status.${inv.status}`) }}
                </span>
                <span v-if="inv.entry_number" class="ml-1 text-xs text-gray-600">
                  {{
                    t('admin.supplierInvoices.bilag', {
                      number: inv.entry_number,
                    })
                  }}
                </span>
              </td>
              <td class="whitespace-nowrap px-3 py-2 text-right">
                <button type="button" class="min-h-11 px-2 text-brand-700 underline" @click="openPdf(inv)">
                  {{ t('admin.supplierInvoices.pdf') }}
                </button>
                <template v-if="canEdit && inv.status !== 'booked'">
                  <button type="button" class="min-h-11 px-2 text-brand-700 underline" @click="edit(inv)">
                    {{ t('common.edit') }}
                  </button>
                  <button type="button" class="min-h-11 px-2 text-red-700 underline" @click="remove(inv)">
                    {{ t('common.delete') }}
                  </button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <SuppliersPanel :suppliers="suppliers" :accounts="expenseAccounts" :can-edit="canEdit" @changed="load" />

    <SupplierInvoiceForm
      v-if="editing"
      :invoice="editing"
      :suppliers="suppliers"
      :accounts="expenseAccounts"
      @supplier-created="reloadSuppliers"
      @close="editing = null"
      @saved="onSaved"
    />
  </div>
</template>
