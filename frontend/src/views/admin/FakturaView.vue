<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter, RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, FilePlus, Users, Receipt, Send, Ban, Inbox, Archive, DownloadCloud, ArrowLeft as Back } from 'lucide-vue-next'
import FakturaList from '@/components/admin/FakturaList.vue'
import SingleFakturaModal from '@/components/admin/SingleFakturaModal.vue'
import GroupFakturaTab from '@/components/admin/GroupFakturaTab.vue'
import PdfArkivView from '@/views/admin/PdfArkivView.vue'
import LastUpdated from '@/components/ui/LastUpdated.vue'
import { useFreshTotp } from '@/composables/useFreshTotp'
import { useCan } from '@/composables/useCan'
import { usePaymentDataUpdatedAt } from '@/composables/usePaymentDataUpdatedAt'

const { t } = useI18n()
const { updatedAt: paymentsUpdatedAt } = usePaymentDataUpdatedAt()
const route = useRoute()
const router = useRouter()

type Tab = 'create' | 'drafts' | 'voided' | 'sent' | 'archive' | 'imported'

// Board members without the money role read the lists but cannot create
// fakturas, so the create tab is not theirs (BRY-372).
const { can } = useCan()
const canCreate = can('money')
const defaultTab: Tab = canCreate ? 'create' : 'sent'
const validTabs: Tab[] = canCreate
  ? ['create', 'drafts', 'voided', 'sent', 'archive', 'imported']
  : ['drafts', 'voided', 'sent', 'archive', 'imported']

// The "Importert" tab only appears when the club has historicals migrated
// from a previous system, so it never shows as cruft on a fresh deployment.
const importedCount = ref(0)
async function loadImportedCount() {
  try {
    const res = await fetch('/api/v1/admin/financials/invoices/imported-count', { credentials: 'include' })
    if (res.ok) importedCount.value = (await res.json()).count ?? 0
  } catch {
    importedCount.value = 0
  }
}
loadImportedCount()

const activeTab = computed<Tab>(() => {
  const q = route.query.tab
  const t = typeof q === 'string' ? q : ''
  return (validTabs as string[]).includes(t) ? (t as Tab) : defaultTab
})

watch(
  () => route.query.tab,
  (q) => {
    if (typeof q !== 'string' || !(validTabs as string[]).includes(q)) {
      router.replace({ query: { ...route.query, tab: defaultTab } })
    }
  },
  { immediate: true },
)

type CreateMode = '' | 'single' | 'group'
const createMode = ref<CreateMode>('')
const singleOpen = ref(false)

watch(activeTab, (t) => {
  if (t !== 'create') {
    createMode.value = ''
    singleOpen.value = false
  }
})

const { ensureFreshTotp } = useFreshTotp()

// TOTP prompt fires at action-button click time so the user re-verifies
// before the form opens, not when they hit Submit. The backend
// RequireFreshTOTP middleware is the hard gate either way.
async function openSingle() {
  if (!(await ensureFreshTotp())) return
  createMode.value = 'single'
  singleOpen.value = true
}
async function openGroup() {
  if (!(await ensureFreshTotp())) return
  createMode.value = 'group'
}
function backToCreate() {
  createMode.value = ''
  singleOpen.value = false
}
// The member card's `?invoice=<n>` deep link narrows one tab to one
// faktura (BRY-759). It must not follow the user to another tab, where it
// would hide every row, the new draft included.
function queryWithoutInvoice() {
  const { invoice: _invoice, ...rest } = route.query
  return rest
}
function onCreated() {
  router.push({ query: { ...queryWithoutInvoice(), tab: 'drafts' } })
}

const tabs = computed<{ id: Tab; icon: typeof FilePlus; labelKey: string }[]>(() => {
  const base = [
    ...(canCreate ? [{ id: 'create' as Tab, icon: FilePlus, labelKey: 'admin.faktura.tabs.create' }] : []),
    { id: 'drafts' as Tab, icon: Inbox, labelKey: 'admin.faktura.tabs.drafts' },
    { id: 'voided' as Tab, icon: Ban, labelKey: 'admin.faktura.tabs.voided' },
    { id: 'sent' as Tab, icon: Send, labelKey: 'admin.faktura.tabs.sent' },
    { id: 'archive' as Tab, icon: Archive, labelKey: 'admin.faktura.tabs.archive' },
  ]
  if (importedCount.value > 0) {
    base.push({ id: 'imported' as Tab, icon: DownloadCloud, labelKey: 'admin.faktura.tabs.imported' })
  }
  return base
})
</script>

<template>
  <div>
    <div class="mb-3 flex items-center gap-2">
      <RouterLink to="/admin/accounting" class="text-sm text-gray-600 hover:text-gray-900">
        <ArrowLeft class="inline h-4 w-4" /> {{ t('admin.accounting.title') }}
      </RouterLink>
    </div>

    <h1 class="text-2xl font-bold text-gray-900">{{ t('admin.faktura.title') }}</h1>
    <p class="mt-1 text-sm text-gray-600">{{ t('admin.faktura.subtitle') }}</p>
    <LastUpdated :at="paymentsUpdatedAt" class="mt-1" />

    <div class="mt-4 border-b border-gray-200">
      <nav class="-mb-px flex gap-2 overflow-x-auto" :aria-label="t('admin.faktura.tabsAria')">
        <RouterLink
          v-for="tab in tabs"
          :key="tab.id"
          :to="{ query: { ...queryWithoutInvoice(), tab: tab.id } }"
          :aria-current="activeTab === tab.id ? 'page' : undefined"
          active-class=""
          exact-active-class=""
          :class="[
            'inline-flex items-center gap-2 whitespace-nowrap border-b-2 px-3 py-2 text-sm font-medium',
            activeTab === tab.id
              ? 'border-brand-600 text-brand-700'
              : 'border-transparent text-gray-500 hover:border-gray-300 hover:text-gray-700',
          ]"
        >
          <component :is="tab.icon" class="h-4 w-4" />
          {{ t(tab.labelKey) }}
        </RouterLink>
      </nav>
    </div>

    <div class="mt-5">
      <div v-if="activeTab === 'create'">
        <div v-if="createMode === ''" class="grid gap-4 sm:grid-cols-2">
          <button
            type="button"
            class="flex items-center gap-3 rounded-lg border border-gray-200 bg-white p-5 text-left transition hover:border-brand-300 hover:shadow-sm"
            @click="openSingle"
          >
            <Receipt class="h-8 w-8 text-brand-600" />
            <div>
              <p class="font-semibold text-gray-900">{{ t('admin.faktura.create.singleTitle') }}</p>
              <p class="text-sm text-gray-500">{{ t('admin.faktura.create.singleDesc') }}</p>
            </div>
          </button>
          <button
            type="button"
            class="flex items-center gap-3 rounded-lg border border-gray-200 bg-white p-5 text-left transition hover:border-brand-300 hover:shadow-sm"
            @click="openGroup"
          >
            <Users class="h-8 w-8 text-brand-600" />
            <div>
              <p class="font-semibold text-gray-900">{{ t('admin.faktura.create.groupTitle') }}</p>
              <p class="text-sm text-gray-500">{{ t('admin.faktura.create.groupDesc') }}</p>
            </div>
          </button>
        </div>

        <div v-else-if="createMode === 'group'">
          <button
            type="button"
            class="mb-3 inline-flex items-center gap-1 text-sm text-gray-600 hover:text-gray-900"
            @click="backToCreate"
          >
            <Back class="h-4 w-4" /> {{ t('admin.faktura.create.back') }}
          </button>
          <GroupFakturaTab @completed="onCreated" />
        </div>

        <SingleFakturaModal
          v-if="createMode === 'single'"
          :open="singleOpen"
          @close="backToCreate"
          @created="onCreated"
        />
      </div>

      <FakturaList v-else-if="activeTab === 'drafts'" status="draft" />
      <FakturaList v-else-if="activeTab === 'sent'" status="sent" />
      <FakturaList v-else-if="activeTab === 'voided'" status="voided" />
      <FakturaList v-else-if="activeTab === 'imported'" status="imported" />
      <PdfArkivView v-else-if="activeTab === 'archive'" embedded />
    </div>
  </div>
</template>
