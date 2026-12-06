<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import Tabs from '@/components/ui/Tabs.vue'
import PowerOutletsTab from '@/components/admin/power/PowerOutletsTab.vue'
import PowerUsageTab from '@/components/admin/power/PowerUsageTab.vue'
import PowerBillingTab from '@/components/admin/power/PowerBillingTab.vue'
import { useCan } from '@/composables/useCan'
import { useFeatures } from '@/composables/useFeatures'

// Strøm (BRY-721, BRY-722): the harbor master registers outlets, assigns
// them to members and enters the kWh each outlet used; the treasurer bills
// the usage in a billing round (Avregning). Every admin viewer reads the
// outlets and usage; WRITE_ROLES.power changes them. Avregning shows for the
// money roles when the accounting feature is on.
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const { can } = useCan()
const { isEnabled } = useFeatures()
const showBilling = computed(() => can('money') && isEnabled('accounting'))

const tabs = computed(() => [
  { value: 'outlets', label: t('power.tabs.outlets') },
  { value: 'usage', label: t('power.tabs.usage') },
  ...(showBilling.value ? [{ value: 'billing', label: t('power.tabs.billing') }] : []),
])

const initial =
  typeof route.query.tab === 'string' && tabs.value.some((x) => x.value === route.query.tab) ? route.query.tab : 'usage'
const tab = ref<string>(initial)
watch(tab, (v) => {
  void router.replace({ query: { ...route.query, tab: v } })
})
</script>

<template>
  <div class="space-y-4">
    <div>
      <h1 class="text-2xl font-bold text-gray-900">{{ t('power.title') }}</h1>
      <p class="mt-1 text-sm text-gray-600">{{ t('power.intro') }}</p>
    </div>
    <div class="overflow-x-auto">
      <Tabs v-model="tab" :tabs="tabs" />
    </div>
    <PowerOutletsTab v-if="tab === 'outlets'" />
    <PowerUsageTab v-else-if="tab === 'usage'" />
    <PowerBillingTab v-else-if="tab === 'billing' && showBilling" />
  </div>
</template>
