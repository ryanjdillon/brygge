<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Plus, Pencil, UserPlus, UserMinus, History } from 'lucide-vue-next'
import Modal from '@/components/ui/Modal.vue'
import MemberSearch, { type MemberHit } from '@/components/members/MemberSearch.vue'
import { useCan } from '@/composables/useCan'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/stores/confirm'
import {
  usePowerOutlets,
  usePowerWrites,
  powerErrorKey,
  formatDateNo,
  todayISO,
  type PowerOutlet,
  type PowerAssignment,
} from '@/composables/usePower'

// Uttak: the club's power outlets and who each one is assigned to. A
// placeholder outlet (U-001, ...) keeps its generated label until the real ID
// is set; renaming it clears the placeholder flag on the server.
const { t } = useI18n()
const toast = useToast()
const confirm = useConfirm()
const { can } = useCan()
const canEdit = can('power')

const { data: outlets, isLoading, isError, refetch } = usePowerOutlets()
const writes = usePowerWrites()

const sorted = computed(() => outlets.value ?? [])

function kwh(n: number): string {
  return n.toLocaleString('nb-NO', { maximumFractionDigits: 3 })
}

// Create and edit ---------------------------------------------------------------

const editorOpen = ref(false)
const editing = ref<PowerOutlet | null>(null)
const form = ref({ label: '', note: '', active: true })
const saving = ref(false)
const formError = ref('')

function openCreate() {
  editing.value = null
  form.value = { label: '', note: '', active: true }
  formError.value = ''
  editorOpen.value = true
}

function openEdit(o: PowerOutlet) {
  editing.value = o
  form.value = { label: o.label, note: o.note, active: o.active }
  formError.value = ''
  editorOpen.value = true
}

async function saveOutlet() {
  if (saving.value) return
  saving.value = true
  formError.value = ''
  try {
    if (editing.value) {
      const o = editing.value
      const body: { label?: string; note?: string; active?: boolean } = {}
      if (form.value.label.trim() !== o.label) body.label = form.value.label.trim()
      if (form.value.note !== o.note) body.note = form.value.note
      if (form.value.active !== o.active) body.active = form.value.active
      await writes.updateOutlet(o.id, body)
    } else {
      await writes.createOutlet({
        label: form.value.label.trim(),
        note: form.value.note,
      })
    }
    editorOpen.value = false
    toast.success(t('power.outlets.saved'))
  } catch (e) {
    formError.value = t(powerErrorKey(e))
  } finally {
    saving.value = false
  }
}

// Assign and release ------------------------------------------------------------

const assignOpen = ref(false)
const assignTarget = ref<PowerOutlet | null>(null)
const assignMember = ref<MemberHit | null>(null)
const assignOn = ref(todayISO())
const releaseOthers = ref(true)
const assignError = ref('')

// The member's other active outlets: when a member moves, the old outlet is
// released in the same step (the box is ticked by default).
const otherOutlets = computed(() =>
  assignMember.value
    ? sorted.value.filter((o) => o.assignment?.user_id === assignMember.value?.id && o.id !== assignTarget.value?.id)
    : [],
)

function openAssign(o: PowerOutlet) {
  assignTarget.value = o
  assignMember.value = null
  assignOn.value = todayISO()
  releaseOthers.value = true
  assignError.value = ''
  assignOpen.value = true
}

async function saveAssign() {
  if (saving.value || !assignTarget.value || !assignMember.value) return
  saving.value = true
  assignError.value = ''
  try {
    if (releaseOthers.value) {
      for (const o of otherOutlets.value) {
        await writes.releaseOutlet(o.id, { released_on: assignOn.value })
      }
    }
    await writes.assignOutlet(assignTarget.value.id, {
      user_id: assignMember.value.id,
      assigned_on: assignOn.value,
    })
    assignOpen.value = false
    toast.success(t('power.outlets.assigned'))
  } catch (e) {
    assignError.value = t(powerErrorKey(e))
  } finally {
    saving.value = false
  }
}

async function release(o: PowerOutlet) {
  if (!o.assignment || saving.value) return
  const ok = await confirm({
    title: t('power.outlets.releaseTitle', { label: o.label }),
    body: t('power.outlets.releaseBody', { name: o.assignment.member_name }),
    confirmLabel: t('power.outlets.release'),
    tone: 'warning',
  })
  if (!ok) return
  saving.value = true
  try {
    await writes.releaseOutlet(o.id, { released_on: todayISO() })
    toast.success(t('power.outlets.released'))
  } catch (e) {
    toast.error(t(powerErrorKey(e)))
  } finally {
    saving.value = false
  }
}

// History -----------------------------------------------------------------------

const historyFor = ref<string | null>(null)
const history = ref<PowerAssignment[]>([])
const historyFailed = ref(false)

async function toggleHistory(o: PowerOutlet) {
  if (historyFor.value === o.id) {
    historyFor.value = null
    return
  }
  historyFor.value = o.id
  history.value = []
  historyFailed.value = false
  try {
    history.value = await writes.listAssignments(o.id)
  } catch {
    historyFailed.value = true
  }
}
</script>

<template>
  <section class="space-y-4" data-testid="power-outlets">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <p class="text-sm text-gray-600">{{ t('power.outlets.intro') }}</p>
      <button
        v-if="canEdit"
        type="button"
        class="inline-flex min-h-11 items-center gap-2 rounded-md bg-brand-600 px-4 text-sm font-medium text-white hover:bg-brand-700"
        data-testid="outlet-create"
        @click="openCreate"
      >
        <Plus class="h-4 w-4" /> {{ t('power.outlets.new') }}
      </button>
    </div>

    <p v-if="isLoading" class="text-sm text-gray-500">{{ t('common.loading') }}…</p>
    <div v-else-if="isError" role="alert" class="rounded-md bg-red-50 p-3 text-sm text-red-700">
      {{ t('power.loadFailed') }}
      <button type="button" class="ml-2 min-h-11 underline" @click="refetch()">
        {{ t('power.retry') }}
      </button>
    </div>
    <p
      v-else-if="sorted.length === 0"
      class="rounded-md border border-dashed border-gray-300 p-6 text-center text-sm text-gray-500"
    >
      {{ t('power.outlets.empty') }}
    </p>

    <ul v-else class="space-y-2">
      <li
        v-for="o in sorted"
        :key="o.id"
        class="rounded-lg border border-gray-200 bg-white p-3"
        :class="{ 'opacity-60': !o.active }"
        data-testid="outlet-row"
        :data-label="o.label"
      >
        <div class="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-semibold text-gray-900">{{ o.label }}</span>
              <span
                v-if="o.is_placeholder"
                class="rounded-full bg-amber-100 px-2 py-0.5 text-xs text-amber-800"
                data-testid="placeholder-chip"
              >
                {{ t('power.outlets.placeholder') }}
              </span>
              <span v-if="!o.active" class="rounded-full bg-gray-200 px-2 py-0.5 text-xs text-gray-700">
                {{ t('power.outlets.inactive') }}
              </span>
            </div>
            <p class="mt-0.5 text-sm text-gray-700">
              <template v-if="o.assignment">
                {{ o.assignment.member_name }}
                <span class="text-gray-500"
                  >·
                  {{
                    t('power.outlets.since', {
                      date: formatDateNo(o.assignment.assigned_on),
                    })
                  }}</span
                >
              </template>
              <span v-else class="text-gray-500">{{ t('power.outlets.free') }}</span>
            </p>
            <p v-if="o.unbilled_count > 0" class="text-xs text-gray-500">
              {{ t('power.outlets.unbilled', { kwh: kwh(o.unbilled_kwh), count: o.unbilled_count }, o.unbilled_count) }}
            </p>
            <p v-if="o.note" class="text-xs text-gray-500">{{ o.note }}</p>
          </div>
          <div class="flex flex-wrap gap-2">
            <template v-if="canEdit">
              <button
                v-if="!o.assignment && o.active"
                type="button"
                class="inline-flex min-h-11 items-center gap-1 rounded-md border border-gray-300 px-3 text-sm"
                data-testid="outlet-assign"
                @click="openAssign(o)"
              >
                <UserPlus class="h-4 w-4" /> {{ t('power.outlets.assign') }}
              </button>
              <button
                v-if="o.assignment"
                type="button"
                class="inline-flex min-h-11 items-center gap-1 rounded-md border border-gray-300 px-3 text-sm"
                data-testid="outlet-release"
                @click="release(o)"
              >
                <UserMinus class="h-4 w-4" /> {{ t('power.outlets.release') }}
              </button>
              <button
                type="button"
                class="inline-flex min-h-11 items-center gap-1 rounded-md border border-gray-300 px-3 text-sm"
                data-testid="outlet-edit"
                @click="openEdit(o)"
              >
                <Pencil class="h-4 w-4" /> {{ t('common.edit') }}
              </button>
            </template>
            <button
              type="button"
              class="inline-flex min-h-11 items-center gap-1 rounded-md border border-gray-300 px-3 text-sm"
              :aria-expanded="historyFor === o.id"
              @click="toggleHistory(o)"
            >
              <History class="h-4 w-4" /> {{ t('power.outlets.history') }}
            </button>
          </div>
        </div>
        <div v-if="historyFor === o.id" class="mt-2 border-t border-gray-100 pt-2 text-sm">
          <p v-if="historyFailed" role="alert" class="text-red-700">
            {{ t('power.loadFailed') }}
          </p>
          <p v-else-if="history.length === 0" class="text-gray-500">
            {{ t('power.outlets.noHistory') }}
          </p>
          <ul v-else class="space-y-1">
            <li v-for="a in history" :key="a.id" class="text-gray-700">
              {{ a.member_name }}: {{ formatDateNo(a.assigned_on) }} –
              {{ a.released_on ? formatDateNo(a.released_on) : t('power.outlets.now') }}
            </li>
          </ul>
        </div>
      </li>
    </ul>

    <Modal
      :open="editorOpen"
      :title="editing ? t('power.outlets.editTitle') : t('power.outlets.newTitle')"
      full-screen-on-mobile
      @update:open="editorOpen = $event"
    >
      <form class="space-y-4" data-testid="outlet-editor" @submit.prevent="saveOutlet">
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.outlets.label') }}
          <input
            v-model="form.label"
            type="text"
            maxlength="40"
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
            :placeholder="editing ? '' : t('power.outlets.labelPlaceholder')"
            :required="!!editing"
          />
        </label>
        <p v-if="editing?.is_placeholder" class="text-xs text-gray-500">
          {{ t('power.outlets.renameHint') }}
        </p>
        <p v-else-if="!editing" class="text-xs text-gray-500">
          {{ t('power.outlets.labelHint') }}
        </p>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.outlets.note') }}
          <input
            v-model="form.note"
            type="text"
            maxlength="500"
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
        <label v-if="editing" class="flex min-h-11 items-center gap-2 text-sm text-gray-700">
          <input v-model="form.active" type="checkbox" class="h-5 w-5" />
          {{ t('power.outlets.activeLabel') }}
        </label>
        <p v-if="formError" role="alert" class="text-sm text-red-700">
          {{ formError }}
        </p>
        <div class="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="min-h-11 rounded-md border border-gray-300 px-4 text-sm"
            @click="editorOpen = false"
          >
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white"
            :disabled="saving"
          >
            {{ t('common.save') }}
          </button>
        </div>
      </form>
    </Modal>

    <Modal
      :open="assignOpen"
      :title="t('power.outlets.assignTitle', { label: assignTarget?.label ?? '' })"
      full-screen-on-mobile
      @update:open="assignOpen = $event"
    >
      <form class="space-y-4" data-testid="outlet-assign-form" @submit.prevent="saveAssign">
        <div>
          <span class="block text-sm font-medium text-gray-700">{{ t('power.member') }}</span>
          <MemberSearch v-model="assignMember" class="mt-1" />
        </div>
        <label class="block text-sm font-medium text-gray-700">
          {{ t('power.outlets.assignedOn') }}
          <input
            v-model="assignOn"
            type="date"
            required
            class="mt-1 block min-h-11 w-full rounded-md border border-gray-300 px-3 text-sm"
          />
        </label>
        <label
          v-if="otherOutlets.length > 0"
          class="flex min-h-11 items-start gap-2 text-sm text-gray-700"
          data-testid="release-others"
        >
          <input v-model="releaseOthers" type="checkbox" class="mt-0.5 h-5 w-5" />
          <span>{{
            t('power.outlets.releaseOthers', {
              labels: otherOutlets.map((o) => o.label).join(', '),
            })
          }}</span>
        </label>
        <p v-if="assignError" role="alert" class="text-sm text-red-700">
          {{ assignError }}
        </p>
        <div class="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            class="min-h-11 rounded-md border border-gray-300 px-4 text-sm"
            @click="assignOpen = false"
          >
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            class="min-h-11 rounded-md bg-brand-600 px-4 text-sm font-medium text-white"
            :disabled="saving || !assignMember"
          >
            {{ t('power.outlets.assign') }}
          </button>
        </div>
      </form>
    </Modal>
  </section>
</template>
