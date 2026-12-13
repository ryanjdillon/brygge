<script setup lang="ts">
import { ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { formatNOK, formatDate } from '@/lib/format'
import { historyStatus, fakturaTab, type FakturaStatusRow, type HistoryStatus } from '@/lib/fakturaStatus'

// The member's fakturas on the admin member card (BRY-759), so the
// treasurer can look up a past faktura without leaving the member. The
// parent shows it only to roles that may read fakturas; the server gates
// the list the same way as the Faktura page.

interface Row extends FakturaStatusRow {
  id: string
  invoice_number: number
  issue_date: string
}

const props = defineProps<{ userId: string }>()

const { t, locale } = useI18n()

const rows = ref<Row[]>([])
const loading = ref(true)
const error = ref<string | null>(null)

async function load(userId: string) {
  loading.value = true
  error.value = null
  try {
    const res = await fetch(
      `/api/v1/admin/financials/invoices?status=all&user_id=${encodeURIComponent(userId)}`,
      { credentials: 'include' },
    )
    if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
    const body = await res.json()
    if (userId !== props.userId) return
    rows.value = body.items ?? []
  } catch (e) {
    if (userId === props.userId) error.value = (e as Error).message
  } finally {
    if (userId === props.userId) loading.value = false
  }
}

watch(() => props.userId, load, { immediate: true })

const statusClass: Record<HistoryStatus, string> = {
  paid: 'bg-emerald-50 text-emerald-800 ring-emerald-200',
  open: 'bg-amber-50 text-amber-800 ring-amber-200',
  overdue: 'bg-red-50 text-red-700 ring-red-200',
  credited: 'bg-sky-50 text-sky-800 ring-sky-200',
  credit_note: 'bg-sky-50 text-sky-800 ring-sky-200',
  voided: 'bg-gray-100 text-gray-600 ring-gray-200',
  draft: 'bg-gray-50 text-gray-700 ring-gray-300',
}

function link(d: Row) {
  return { path: '/admin/accounting/faktura', query: { tab: fakturaTab(d), invoice: String(d.invoice_number) } }
}
</script>

<template>
  <section data-testid="member-faktura-history">
    <h3 class="mb-1 text-xs font-medium uppercase tracking-wide text-gray-500">{{ t('admin.users.fakturaHistory.title') }}</h3>
    <p v-if="loading" class="text-xs text-gray-500">{{ t('common.loading') }}</p>
    <p v-else-if="error" class="rounded-md bg-red-50 px-2 py-1 text-xs text-red-700">
      {{ t('admin.users.fakturaHistory.loadError') }}: {{ error }}
    </p>
    <p v-else-if="!rows.length" class="text-xs text-gray-500" data-testid="faktura-history-empty">
      {{ t('admin.users.fakturaHistory.empty') }}
    </p>
    <ul
      v-else
      class="max-h-64 divide-y divide-gray-100 overflow-y-auto rounded-md border border-gray-200"
      data-testid="faktura-history-list"
    >
      <li v-for="d in rows" :key="d.id" data-testid="faktura-history-row">
        <component
          :is="d.imported ? 'div' : RouterLink"
          v-bind="d.imported ? {} : { to: link(d), title: t('admin.users.fakturaHistory.open', { number: d.invoice_number }) }"
          class="flex min-h-11 flex-col justify-center gap-0.5 px-3 py-2 text-sm md:flex-row md:items-center md:justify-between md:gap-3"
          :class="d.imported ? '' : 'hover:bg-gray-50 focus-visible:bg-gray-50 focus-visible:outline-none'"
        >
          <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <span class="font-mono text-xs" :class="d.imported ? 'text-gray-600' : 'text-blue-600'">#{{ d.invoice_number }}</span>
            <span class="text-xs text-gray-500">{{ formatDate(d.issue_date, locale) }}</span>
            <span
              v-if="d.imported"
              class="rounded-full bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-600 ring-1 ring-inset ring-gray-200"
              data-testid="faktura-history-imported"
            >{{ t('admin.users.fakturaHistory.imported') }}</span>
          </div>
          <div class="flex flex-wrap items-center gap-2 md:justify-end">
            <span class="tabular-nums text-gray-900">{{ formatNOK(Number(d.total_amount)) }}</span>
            <span
              v-if="historyStatus(d)"
              class="rounded-full px-1.5 py-0.5 text-[10px] font-medium ring-1 ring-inset"
              :class="statusClass[historyStatus(d)!]"
              data-testid="faktura-history-status"
            >{{ t(`admin.users.fakturaHistory.status.${historyStatus(d)}`) }}</span>
          </div>
        </component>
      </li>
    </ul>
  </section>
</template>
