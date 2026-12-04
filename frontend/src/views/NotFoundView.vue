<script setup lang="ts">
// Shown for any path no route matches (router catch-all), for example a
// page that was removed.
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'

const { t } = useI18n()
</script>

<template>
  <div class="mx-auto max-w-2xl px-4 py-16 text-center sm:px-6">
    <h1 class="text-2xl font-bold text-slate-900">{{ t('notFound.title') }}</h1>
    <p class="mt-3 text-slate-600">{{ t('notFound.body') }}</p>
    <RouterLink
      to="/"
      class="mt-6 inline-flex min-h-11 items-center justify-center rounded-md bg-slate-900 px-4 py-2 text-sm font-medium text-white hover:bg-slate-700"
    >
      {{ t('notFound.home') }}
    </RouterLink>
  </div>
</template>
