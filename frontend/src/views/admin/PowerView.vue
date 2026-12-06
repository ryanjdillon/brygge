<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import Tabs from '@/components/ui/Tabs.vue'
import PowerOutletsTab from '@/components/admin/power/PowerOutletsTab.vue'
import PowerUsageTab from '@/components/admin/power/PowerUsageTab.vue'

// Strøm (BRY-721): the harbor master registers outlets, assigns them to
// members and enters the kWh each outlet used. Every admin viewer reads the
// page; WRITE_ROLES.power changes it.
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const tabs = computed(() => [
  { value: 'outlets', label: t('power.tabs.outlets') },
  { value: 'usage', label: t('power.tabs.usage') },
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
  </div>
</template>
