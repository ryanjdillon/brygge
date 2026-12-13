<script setup lang="ts">
import { ref, computed, reactive, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useQuery, useMutation, useQueryClient } from '@tanstack/vue-query'
import { useApiClient, unwrap, ApiError } from '@/lib/apiClient'
import { userLifecycleErrorKey } from '@/lib/userLifecycleErrors'
import { canManageMember, assignableRoles } from '@/lib/adminTargets'
import { sortBySlip } from '@/lib/slipSort'
import DockFilter from '@/components/admin/DockFilter.vue'
import SpotFilter, { type SpotFilterValue } from '@/components/admin/SpotFilter.vue'
import NotesFilter, { type NotesFilterValue } from '@/components/admin/NotesFilter.vue'
import HarborShareFilter, { type HarborShareFilterValue } from '@/components/admin/HarborShareFilter.vue'
import SortableTh from '@/components/admin/SortableTh.vue'
import SlipCell from '@/components/admin/SlipCell.vue'
import ColumnSelector, { type ColumnDef } from '@/components/admin/ColumnSelector.vue'
import InvoiceStatusChip, { type InvoiceState } from '@/components/admin/InvoiceStatusChip.vue'
import DeliveryStatusBadge from '@/components/admin/DeliveryStatusBadge.vue'
import { UserPlus, Upload, Download, X, Pencil, Ban, RotateCcw, Link2 } from 'lucide-vue-next'
import BoatForm, { type BoatFormValue } from '@/components/boats/BoatForm.vue'
import BoatCard from '@/components/boats/BoatCard.vue'
import BulkInvoicesModal from '@/components/admin/BulkInvoicesModal.vue'
import HarborShareImportModal from '@/components/admin/HarborShareImportModal.vue'
import MemberFakturaHistory from '@/components/admin/MemberFakturaHistory.vue'
import { canViewAdmin } from '@/lib/adminAccess'
import { useFeatures } from '@/composables/useFeatures'
import { Receipt } from 'lucide-vue-next'
import type { components } from '@/types/api'
import { formatName, formatDate } from '@/lib/format'
import { useRangeSelect } from '@/composables/useRangeSelect'
import { useAuthStore } from '@/stores/auth'
import { useFreshTotp } from '@/composables/useFreshTotp'
import { copyPayLink as copyPayLinkFor, payLinkErrorKey } from '@/composables/useCopyPayLink'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/stores/confirm'
import Input from '@/components/ui/form/Input.vue'
import Textarea from '@/components/ui/form/Textarea.vue'
import Checkbox from '@/components/ui/form/Checkbox.vue'
import Select from '@/components/ui/form/Select.vue'
import DateInput from '@/components/ui/form/DateInput.vue'
import FileInput from '@/components/ui/form/FileInput.vue'

type User = components['schemas']['AdminUser'] & { deactivated_at?: string | null }
type CreateBody = components['schemas']['AdminUserCreate']
type UpdateBody = components['schemas']['AdminUserUpdate']
type ImportRow = components['schemas']['ImportUsersResultRow']

const { t, locale } = useI18n()
const client = useApiClient()
const queryClient = useQueryClient()
const auth = useAuthStore()
const { isEnabled } = useFeatures()
// The faktura history reads the Faktura list endpoint, which admits the
// same roles as the admin area and only with accounting on (BRY-759).
const showFakturaHistory = computed(() => isEnabled('accounting') && canViewAdmin(auth.user?.roles ?? []))
const { ensureFreshTotp, totpAwareFetch } = useFreshTotp()
const confirm = useConfirm()
const toast = useToast()

// Copies the member's durable payables link (BRY-275) so staff can hand a member
// their personal "pay my fakturas" page via SMS/chat. No fresh-TOTP gate — a
// benign read that only ensures the token exists (same as the per-invoice link).
async function copyUserPayLink(userId: string) {
  const r = await copyPayLinkFor(`/api/v1/admin/financials/users/${userId}/pay-link`)
  if (r.ok) {
    toast.success(t('admin.payLink.copied'))
  } else {
    toast.error(t(payLinkErrorKey(r.reason)))
  }
}

type SortField = 'first_name' | 'last_name' | 'email' | 'phone' | 'slip' | 'membership' | 'slip_fee' | 'harbor_share' | 'member_since'
const sortField = ref<SortField>('last_name')
const sortDir = ref<'asc' | 'desc'>('asc')
const sortParam = computed(() => (sortDir.value === 'desc' ? '-' : '') + sortField.value)

const spotFilter = ref<SpotFilterValue>('')
const dockFilter = ref<string>('')
const notesFilter = ref<NotesFilterValue>('')
const harborShareFilter = ref<HarborShareFilterValue>('')
// Account lifecycle, plus two views of self-service joining (BRY-634):
// applicants who have not paid yet, and members who joined this year.
const statusFilter = ref<'' | 'deactivated' | 'all' | 'applicant' | 'new_this_year'>('')

// Member-table column visibility. Persisted per-browser in localStorage
// so a club admin's preferred view survives reloads. The two flagged
// columns (`#`, selection checkbox, actions) are always visible; only
// the data-bearing columns toggle.
const ALL_COLUMNS: ColumnDef[] = [
  { key: 'first_name', labelKey: 'admin.users.firstName' },
  { key: 'last_name',  labelKey: 'admin.users.lastName' },
  { key: 'email',      labelKey: 'admin.users.email' },
  { key: 'phone',      labelKey: 'admin.users.phone' },
  { key: 'slip',       labelKey: 'admin.users.spot' },
  { key: 'boat',       labelKey: 'admin.columns.boat' },
  { key: 'membership', labelKey: 'admin.columns.membership' },
  { key: 'slip_fee',   labelKey: 'admin.columns.slipFee' },
  { key: 'harbor_share', labelKey: 'admin.columns.harborShare' },
  { key: 'member_since', labelKey: 'admin.columns.memberSince' },
  { key: 'notes',      labelKey: 'admin.columns.notes' },
  { key: 'roles',      labelKey: 'admin.users.roles' },
]
const DEFAULT_VISIBLE = ['first_name', 'last_name', 'email', 'phone', 'slip', 'roles']
const COLUMNS_STORAGE_KEY = 'brygge.admin.users.columns'

function loadVisibleColumns(): string[] {
  try {
    const raw = localStorage.getItem(COLUMNS_STORAGE_KEY)
    if (!raw) return DEFAULT_VISIBLE
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return DEFAULT_VISIBLE
    const valid = new Set(ALL_COLUMNS.map((c) => c.key))
    return (parsed as string[]).filter((k) => valid.has(k))
  } catch {
    return DEFAULT_VISIBLE
  }
}

const visibleColumns = ref<string[]>(loadVisibleColumns())
watch(visibleColumns, (next) => {
  try { localStorage.setItem(COLUMNS_STORAGE_KEY, JSON.stringify(next)) } catch { /* ignore */ }
}, { deep: true })
const visible = computed(() => new Set(visibleColumns.value))

const PAGE_SIZE = 100
const offset = ref(0)

// Two-stage search: `searchInput` mirrors the textbox for instant
// keystroke feedback; `searchQuery` is the value actually sent to the
// API, debounced 250ms so we don't burn a request per keystroke.
const searchInput = ref('')
const searchQuery = ref('')
let searchDebounce: ReturnType<typeof setTimeout> | null = null
function onSearchInput() {
  if (searchDebounce) clearTimeout(searchDebounce)
  searchDebounce = setTimeout(() => {
    searchQuery.value = searchInput.value.trim()
    offset.value = 0
  }, 250)
}

const { data: usersResponse, isLoading, isError } = useQuery({
  queryKey: ['admin', 'users', sortParam, spotFilter, dockFilter, notesFilter, harborShareFilter, statusFilter, searchQuery, offset],
  queryFn: async () =>
    unwrap(
      await client.GET('/api/v1/admin/users', {
        params: {
          query: {
            limit: PAGE_SIZE,
            offset: offset.value,
            sort: sortParam.value,
            ...(spotFilter.value ? { spot: spotFilter.value } : {}),
            ...(dockFilter.value ? { dock: dockFilter.value } : {}),
            ...(notesFilter.value ? { notes: notesFilter.value } : {}),
            ...(harborShareFilter.value ? { harbor_share: harborShareFilter.value } : {}),
            status: statusFilter.value || undefined,
            ...(searchQuery.value ? { q: searchQuery.value } : {}),
          },
        },
      }),
    ),
})

// Members whose current address hard-bounced, for the badge by the email
// and the alert in the detail modal. Club-wide, so one fetch per list load;
// the ['admin', 'users'] prefix makes a saved edit refetch it, which is
// what clears the flag once the address is corrected.
type EmailBounce = components['schemas']['AdminEmailBounce']
const { data: bouncesResponse } = useQuery({
  queryKey: ['admin', 'users', 'email-bounces'],
  queryFn: async () => unwrap(await client.GET('/api/v1/admin/users/email-bounces')),
})
function emailBounce(userId: string): EmailBounce | undefined {
  return bouncesResponse.value?.bounces?.[userId]
}
function bounceBadgeLabel(b: EmailBounce): string {
  if (b.status === 'complaint') return t('admin.users.emailBounce.badgeComplaint')
  if (b.status === 'suppressed') return t('admin.users.emailBounce.badgeSuppressed')
  return t('admin.users.emailBounce.badge')
}
function bounceAlert(b: EmailBounce): string {
  const date = formatDate(b.at, locale.value)
  if (b.status === 'complaint') return t('admin.users.emailBounce.alertComplaint', { date })
  if (b.status === 'suppressed') return t('admin.users.emailBounce.alertSuppressed', { date })
  return b.detail
    ? t('admin.users.emailBounce.alert', { date, detail: b.detail })
    : t('admin.users.emailBounce.alertNoDetail', { date })
}

function onSpotFilterChange() {
  offset.value = 0
}

function onStatusFilterChange() {
  offset.value = 0
}

function onDockFilterChange() {
  offset.value = 0
}

function onNotesFilterChange() {
  offset.value = 0
}

function onHarborShareFilterChange() {
  offset.value = 0
}

// Slip picker — fetched once per modal-open, lightweight raw fetch since
// the openapi-fetch typing for /admin/slips wraps the row shape in a
// PaginatedResponse the codegen doesn't fully express.
type SlipOption = {
  id: string
  number: string
  section: string
  status: string
  occupant_id: string | null
}
const slipOptions = ref<SlipOption[]>([])
const slipsLoading = ref(false)
// Eagerly preload the slip list on mount so the dock-filter dropdown
// has options to render. Cheap (~hundreds of rows max) and the same
// data feeds the slip-picker inside the user-edit modal.
onMounted(() => { loadSlips({ force: false }) })

const dockOptions = computed<string[]>(() => {
  const set = new Set<string>()
  for (const s of slipOptions.value) {
    if (s.section) set.add(s.section)
  }
  return [...set].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }))
})

// Always refetch — occupancy changes as slips get assigned/released
// elsewhere (this session, another tab, another admin), and a stale
// cache here would show occupied slips as available in the picker.
// Caller can pass { force: false } to opt back into the one-shot cache
// for the dock-filter dropdown's mount-time prefetch.
async function loadSlips({ force = true }: { force?: boolean } = {}) {
  if (!force && slipOptions.value.length > 0) return
  slipsLoading.value = true
  try {
    const res = await fetch('/api/v1/admin/slips?limit=500', { credentials: 'include' })
    if (!res.ok) return
    const body = await res.json()
    slipOptions.value = (body.items ?? body.data ?? []).map((s: any) => ({
      id: s.id,
      number: s.number,
      section: s.section,
      status: s.status,
      occupant_id: s.occupant_id ?? null,
    }))
  } finally {
    slipsLoading.value = false
  }
}

const users = computed<User[]>(() => (usersResponse.value?.users ?? []) as User[])
const totalCount = computed(() => usersResponse.value?.total_count ?? 0)
const pageStart = computed(() => (totalCount.value === 0 ? 0 : offset.value + 1))
const pageEnd = computed(() => Math.min(offset.value + users.value.length, totalCount.value))
const hasPrev = computed(() => offset.value > 0)
const hasNext = computed(() => offset.value + PAGE_SIZE < totalCount.value)

function setSort(field: SortField) {
  if (sortField.value === field) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortField.value = field
    sortDir.value = 'asc'
  }
  offset.value = 0
}

function nextPage() { if (hasNext.value) offset.value += PAGE_SIZE }
function prevPage() { if (hasPrev.value) offset.value = Math.max(0, offset.value - PAGE_SIZE) }

const editingRoles = ref<Record<string, string[]>>({})

async function startEditRoles(user: User) {
  if (!canManage(user)) return
  if (!(await ensureFreshTotp())) return
  editingRoles.value[user.id] = [...(user.roles ?? [])]
}

function cancelEditRoles(userId: string) {
  delete editingRoles.value[userId]
}

const { mutate: updateRoles } = useMutation({
  mutationFn: async ({ userId, roles }: { userId: string; roles: string[] }) =>
    unwrap(await client.PUT('/api/v1/admin/users/{userID}/roles', {
      params: { path: { userID: userId } },
      body: { roles } as any,
    })),
  onSuccess: (_, { userId }) => {
    delete editingRoles.value[userId]
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  },
  onError: (err) => {
    toast.error(t(userLifecycleErrorKey(err instanceof ApiError ? err.code : undefined)))
  },
})

const ALL_ROLES = [
  'member', 'slip_holder', 'board', 'harbor_master', 'treasurer', 'admin',
  'chair', 'vice_chair', 'deputy', 'secretary',
]
// The board cannot grant admin, so the role picker does not offer it.
const allRoles = computed(() => assignableRoles(auth.hasRole('admin'), ALL_ROLES))

// --- Multiselect for bulk actions ---
const selectedIds = ref<Set<string>>(new Set())
const showBulkInvoices = ref(false)

const allOnPageSelected = computed(() =>
  users.value.length > 0 && users.value.every((u) => selectedIds.value.has(u.id)),
)
const someOnPageSelected = computed(() =>
  users.value.some((u) => selectedIds.value.has(u.id)) && !allOnPageSelected.value,
)

const { onCheckboxClick: onUserCheckboxClick, resetAnchor } = useRangeSelect(
  selectedIds,
  () => users.value as { id: string }[],
)
function togglePage() {
  const next = new Set(selectedIds.value)
  if (allOnPageSelected.value) {
    for (const u of users.value) next.delete(u.id)
  } else {
    for (const u of users.value) next.add(u.id)
  }
  selectedIds.value = next
  resetAnchor()
}
function clearSelection() {
  selectedIds.value = new Set()
  resetAnchor()
}

async function selectAllFiltered() {
  // Hit /admin/users with the same filters but full count, harvest ids.
  const result = await client.GET('/api/v1/admin/users', {
    params: {
      query: {
        limit: Math.max(totalCount.value, 1),
        offset: 0,
        sort: sortParam.value,
        ...(spotFilter.value ? { spot: spotFilter.value } : {}),
        ...(dockFilter.value ? { dock: dockFilter.value } : {}),
        ...(notesFilter.value ? { notes: notesFilter.value } : {}),
        ...(harborShareFilter.value ? { harbor_share: harborShareFilter.value } : {}),
        status: statusFilter.value || undefined,
        ...(searchQuery.value ? { q: searchQuery.value } : {}),
      },
    },
  })
  const all = result.data?.users ?? []
  const next = new Set(selectedIds.value)
  for (const u of all) next.add(u.id)
  selectedIds.value = next
}

const userNamesById = computed(() => {
  const m: Record<string, string> = {}
  for (const u of users.value) m[u.id] = formatName(u as any)
  return m
})

async function openBulkInvoices() {
  if (!(await ensureFreshTotp())) return
  showBulkInvoices.value = true
}
function closeBulkInvoices() {
  showBulkInvoices.value = false
}
function bulkInvoicesCompleted() {
  // Drafts created — drop selection so the next click won't re-target
  // the same set on a re-open.
  clearSelection()
}

// roleLabel returns the localized display name for a role identifier,
// falling back to the raw key if no translation is registered (so new
// roles added on the backend don't blow up the UI before locales catch
// up).
function roleLabel(role: string): string {
  const key = `admin.users.role.${role}`
  const label = t(key)
  return label === key ? role : label
}

// roleBadgeClass colors a role chip so color carries meaning: ordinary
// members stay quiet gray, board/officer roles read as teal (the club
// officer/info color), and admins get the deep brand navy. Mirrors the
// brand-refresh role mapping.
const officerRoles = new Set([
  'board', 'chair', 'vice_chair', 'deputy', 'secretary', 'treasurer', 'harbor_master',
])
function roleBadgeClass(role: string): string {
  if (role === 'admin') return 'bg-[#04142a] text-white'
  if (officerRoles.has(role)) return 'bg-brand-100 text-brand-800'
  return 'bg-gray-100 text-gray-700'
}

// Harbor share (moloandel, BRD-14): ownership is the flag; the paid date is
// optional because buy-ins before 2026 have no known date.
function harborShareLabel(u: User): string {
  if (!u.harbor_share_owner) return ''
  return u.harbor_share_paid_on
    ? t('admin.users.harborShareYesPaid', { date: formatDate(u.harbor_share_paid_on, locale.value) })
    : t('admin.users.harborShareYesUnknownDate')
}

function toggleRole(userId: string, role: string) {
  const roles = editingRoles.value[userId]
  if (!roles) return
  const idx = roles.indexOf(role)
  if (idx >= 0) roles.splice(idx, 1)
  else roles.push(role)
}

async function toastLifecycleError(res: Response) {
  const body = await res.json().catch(() => null)
  toast.error(t(userLifecycleErrorKey(body?.code)))
}

// An admin target can only be changed by an admin, so the board is not offered
// the controls for one (the server refuses it either way).
function canManage(user: User) {
  return canManageMember(auth.hasRole('admin'), user.roles)
}

async function deactivateUser(userId: string) {
  if (!(await ensureFreshTotp())) return
  const ok = await confirm({
    title: t('admin.users.deactivate'),
    body: t('admin.users.deactivateConfirm'),
    confirmLabel: t('admin.users.deactivate'),
    tone: 'warning',
  })
  if (!ok) return
  const res = await totpAwareFetch(`/api/v1/admin/users/${userId}/deactivate`, {
    method: 'POST',
    credentials: 'include',
  })
  if (res.ok) {
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  } else {
    await toastLifecycleError(res)
  }
}

async function reactivateUser(userId: string) {
  if (!(await ensureFreshTotp())) return
  const ok = await confirm({
    title: t('admin.users.reactivate'),
    body: t('admin.users.reactivateConfirm'),
    confirmLabel: t('admin.users.reactivate'),
    tone: 'info',
  })
  if (!ok) return
  const res = await totpAwareFetch(`/api/v1/admin/users/${userId}/reactivate`, {
    method: 'POST',
    credentials: 'include',
  })
  if (res.ok) {
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  } else {
    await toastLifecycleError(res)
  }
}

// --- Detail + edit modal ---
type UserBoat = {
  id: string
  name: string
  type: string
  manufacturer: string
  model: string
  length_m: number | null
  beam_m: number | null
  draft_m: number | null
  weight_kg: number | null
  registration_number: string
  measurements_confirmed: boolean
  boat_model_id: string | null
}
const detailUser = ref<User | null>(null)
const detailBounce = computed(() => (detailUser.value ? emailBounce(detailUser.value.id) : undefined))
const userBoats = ref<UserBoat[]>([])
const boatsLoading = ref(false)
// 'new' = adding, otherwise the boat id being edited
const editingBoatId = ref<string | null>(null)
const editingBoat = ref<UserBoat | null>(null)
const boatError = ref<string | null>(null)
const boatSaving = ref(false)

const userBoatsError = ref<string | null>(null)

async function loadUserBoats(userId: string) {
  boatsLoading.value = true
  userBoatsError.value = null
  try {
    // Use openapi-fetch via the shared client so the request goes
    // through the same auth + TOTP-retry middleware as every other
    // admin call. Raw fetch silently swallowed 403/totp_fresh_required
    // because it didn't run the retry hook.
    const result = await client.GET('/api/v1/admin/users/{userID}', {
      params: { path: { userID: userId } },
    })
    if (!result.response.ok) {
      userBoatsError.value = `${result.response.status} ${result.response.statusText}`
      console.error('loadUserBoats failed', userId, result.response.status, result.error)
      userBoats.value = []
      return
    }
    // The endpoint actually returns { user, boats, payments } even
    // though its OpenAPI stub claims it returns AdminUser directly.
    // Accept either shape: top-level boats array, or boats nested
    // under user.boats (older deploys), or fall back to empty.
    const data = result.data as unknown as { boats?: unknown; user?: { boats?: unknown } } | undefined
    const raw = data?.boats ?? data?.user?.boats ?? []
    if (!Array.isArray(raw)) {
      console.warn('loadUserBoats: unexpected response shape', data)
      userBoats.value = []
      return
    }
    userBoats.value = raw as UserBoat[]
  } catch (err) {
    console.error('loadUserBoats threw', err)
    userBoatsError.value = (err as Error)?.message ?? 'error'
    userBoats.value = []
  } finally {
    boatsLoading.value = false
  }
}

async function startEditBoat(b: UserBoat) {
  if (!(await ensureFreshTotp())) return
  editingBoatId.value = b.id
  editingBoat.value = b
  boatError.value = null
}

async function startAddBoat() {
  if (!(await ensureFreshTotp())) return
  editingBoatId.value = 'new'
  editingBoat.value = null
  boatError.value = null
}

function cancelBoatEdit() {
  editingBoatId.value = null
  editingBoat.value = null
  boatError.value = null
}

async function saveBoat(value: BoatFormValue & { approve?: boolean }) {
  if (!detailUser.value) return
  if (!(await ensureFreshTotp())) return
  const userId = detailUser.value.id
  boatError.value = null
  boatSaving.value = true
  try {
    const isNew = editingBoatId.value === 'new'
    const url = isNew
      ? `/api/v1/admin/users/${userId}/boats`
      : `/api/v1/admin/users/${userId}/boats/${editingBoatId.value}`
    const res = await totpAwareFetch(url, {
      method: isNew ? 'POST' : 'PUT',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(value),
    })
    if (!res.ok) {
      boatError.value = `${res.status} ${res.statusText}`
      return
    }
    await loadUserBoats(userId)
    cancelBoatEdit()
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  } catch (err: any) {
    boatError.value = err?.message ?? 'error'
  } finally {
    boatSaving.value = false
  }
}

async function deleteBoat(boatId: string) {
  if (!detailUser.value) return
  if (!(await ensureFreshTotp())) return
  const ok = await confirm({
    title: t('common.delete'),
    body: t('admin.users.boatDeleteConfirm'),
    confirmLabel: t('common.delete'),
    tone: 'danger',
  })
  if (!ok) return
  const userId = detailUser.value.id
  const res = await totpAwareFetch(`/api/v1/admin/users/${userId}/boats/${boatId}`, {
    method: 'DELETE',
    credentials: 'include',
  })
  if (res.ok) {
    await loadUserBoats(userId)
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  }
}
const detailEditing = ref(false)
const detailError = ref<string | null>(null)
const editForm = reactive<UpdateBody>({})
const editRoles = ref<string[]>([])
type BoatSlip = { slip_id: string; assignment_type: 'permanent' | 'seasonal' }
const editBoatSlips = ref<Record<string, BoatSlip>>({})
const initialBoatSlips = ref<Record<string, BoatSlip>>({})
const savingEdit = ref(false)

function openDetail(user: User) {
  detailUser.value = user
  detailEditing.value = false
  detailError.value = null
  userBoats.value = []
  editingBoatId.value = null
  loadUserBoats(user.id)
}

// Deep-link: /admin/users?user=<id> (e.g. from a faktura row or a board
// notice email) opens that user's detail panel once the list has loaded.
// A member outside the listed page or filter (a deactivated member, or one
// past the first page) is fetched on its own. Following a second link while
// the page is open switches to that member.
const route = useRoute()
let deepLinkTarget = ''
let deepLinkFetched = false
watch(
  [users, isLoading, () => route.query.user],
  async ([list, loading, query]) => {
    const target = typeof query === 'string' ? query : ''
    if (target !== deepLinkTarget) {
      deepLinkTarget = target
      deepLinkFetched = false
      if (target && detailUser.value && detailUser.value.id !== target) closeDetail()
    }
    if (!target || detailUser.value || loading) return
    const u = list.find((x) => x.id === target)
    if (u) {
      openDetail(u)
      return
    }
    if (deepLinkFetched) return
    deepLinkFetched = true
    const result = await client.GET('/api/v1/admin/users/{userID}', {
      params: { path: { userID: target } },
    })
    const fetched = (result.data as unknown as { user?: User } | undefined)?.user
    if (result.response.ok && fetched && !detailUser.value) openDetail(fetched)
  },
  { immediate: true },
)

function closeDetail() {
  detailUser.value = null
  detailEditing.value = false
  userBoats.value = []
  editingBoatId.value = null
}

async function startDetailEdit() {
  if (!detailUser.value) return
  if (!(await ensureFreshTotp())) return
  const u = detailUser.value
  Object.assign(editForm, {
    email: u.email ?? '',
    first_name: u.first_name ?? '',
    last_name: u.last_name ?? '',
    phone: u.phone ?? '',
    address_line: u.address_line ?? '',
    postal_code: u.postal_code ?? '',
    city: u.city ?? '',
    is_local: !!u.is_local,
    admin_notes: u.admin_notes ?? '',
    harbor_share_owner: !!u.harbor_share_owner,
    harbor_share_paid_on: u.harbor_share_paid_on ?? '',
  })
  editRoles.value = [...(u.roles ?? [])]
  // Build per-boat slip map keyed by boat_id from the user.slips
  // aggregation. Boats with no active slip stay absent until the user
  // assigns one in the dropdown.
  const map: Record<string, BoatSlip> = {}
  for (const s of ((u as any).slips ?? [])) {
    if (s.boat_id) {
      map[s.boat_id as string] = {
        slip_id: s.slip_id,
        assignment_type: s.assignment_type === 'seasonal' ? 'seasonal' : 'permanent',
      }
    }
  }
  editBoatSlips.value = map
  initialBoatSlips.value = JSON.parse(JSON.stringify(map))
  detailError.value = null
  detailEditing.value = true
  loadSlips()
}

function getBoatSlip(boatId: string): BoatSlip {
  return editBoatSlips.value[boatId] ?? { slip_id: '', assignment_type: 'permanent' }
}

function setBoatSlipId(boatId: string, slipId: string) {
  const cur = editBoatSlips.value[boatId] ?? { slip_id: '', assignment_type: 'permanent' as const }
  editBoatSlips.value = { ...editBoatSlips.value, [boatId]: { ...cur, slip_id: slipId } }
}

function setBoatSlipType(boatId: string, t: 'permanent' | 'seasonal') {
  const cur = editBoatSlips.value[boatId] ?? { slip_id: '', assignment_type: 'permanent' as const }
  editBoatSlips.value = { ...editBoatSlips.value, [boatId]: { ...cur, assignment_type: t } }
}

async function openEditDirect(user: User) {
  if (!canManage(user)) return
  openDetail(user)
  await startDetailEdit()
}

// The board's "can't rejoin" mark (BRY-476) is its own action rather than a
// field of the edit form: it is fresh-TOTP gated and audited on its own, so
// the step-up is asked for on the click and the PATCH carries only the mark.
// The box only changes once the server has stored it.
const rejoinSaving = ref(false)
async function onRejoinBlockedChange(event: Event) {
  const box = event.target as HTMLInputElement
  const blocked = box.checked
  box.checked = !blocked
  const u = detailUser.value
  if (!u || !canManage(u)) return
  if (!(await ensureFreshTotp())) return
  rejoinSaving.value = true
  try {
    await unwrap(await client.PATCH('/api/v1/admin/users/{userID}', {
      params: { path: { userID: u.id } },
      body: { rejoin_blocked: blocked },
    }))
    if (detailUser.value?.id === u.id) detailUser.value = { ...detailUser.value, rejoin_blocked: blocked }
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  } catch (err) {
    toast.error(err instanceof ApiError && err.code
      ? t(userLifecycleErrorKey(err.code))
      : t('admin.users.updateError'))
  } finally {
    rejoinSaving.value = false
  }
}

// The paid date needs an owner (DB CHECK), so unticking ownership clears it.
function setEditHarborShareOwner(owner: boolean) {
  editForm.harbor_share_owner = owner
  if (!owner) editForm.harbor_share_paid_on = ''
}

function toggleEditRole(role: string) {
  const idx = editRoles.value.indexOf(role)
  if (idx >= 0) editRoles.value.splice(idx, 1)
  else editRoles.value.push(role)
}

async function submitEdit() {
  if (!detailUser.value) return
  const u = detailUser.value
  detailError.value = null
  savingEdit.value = true
  try {
    await unwrap(await client.PATCH('/api/v1/admin/users/{userID}', {
      params: { path: { userID: u.id } },
      body: { ...editForm },
    }))

    // Roles diff — call the dedicated endpoint only if the set changed.
    const before = new Set(u.roles ?? [])
    const after = new Set(editRoles.value)
    const sameRoles = before.size === after.size && [...before].every((r) => after.has(r))
    if (!sameRoles) {
      await unwrap(await client.PUT('/api/v1/admin/users/{userID}/roles', {
        params: { path: { userID: u.id } },
        body: { roles: editRoles.value } as any,
      }))
    }

    // Per-boat slip diff. For each boat where (slip_id, type) changed
    // vs. initial, hit PUT /admin/users/{id}/boats/{bid}/slip — passing
    // slip_id=null releases. Releases must run before adds so a user
    // can swap a slip from boat A to boat B in one save without
    // tripping the per-slip vacancy check.
    const releases: { boatId: string }[] = []
    const writes: { boatId: string; slipId: string; type: 'permanent' | 'seasonal' }[] = []
    const boatIds = new Set([
      ...Object.keys(editBoatSlips.value),
      ...Object.keys(initialBoatSlips.value),
    ])
    for (const bid of boatIds) {
      const cur = editBoatSlips.value[bid] ?? { slip_id: '', assignment_type: 'permanent' as const }
      const prev = initialBoatSlips.value[bid] ?? { slip_id: '', assignment_type: 'permanent' as const }
      if (cur.slip_id === prev.slip_id && cur.assignment_type === prev.assignment_type) continue
      if (!cur.slip_id) {
        releases.push({ boatId: bid })
      } else {
        writes.push({ boatId: bid, slipId: cur.slip_id, type: cur.assignment_type })
      }
    }
    const slipsChanged = releases.length > 0 || writes.length > 0
    for (const r of releases) {
      await unwrap(await client.PUT('/api/v1/admin/users/{userID}/boats/{boatID}/slip' as any, {
        params: { path: { userID: u.id, boatID: r.boatId } },
        body: { slip_id: null } as any,
      }))
    }
    for (const w of writes) {
      await unwrap(await client.PUT('/api/v1/admin/users/{userID}/boats/{boatID}/slip' as any, {
        params: { path: { userID: u.id, boatID: w.boatId } },
        body: { slip_id: w.slipId, assignment_type: w.type } as any,
      }))
    }

    detailEditing.value = false
    closeDetail()
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
    // Slip occupancy may have flipped — refresh the cached picker list
    // so the next edit sees the new state.
    if (slipsChanged) loadSlips()
  } catch (err: any) {
    detailError.value = err instanceof ApiError && err.code
      ? t(userLifecycleErrorKey(err.code))
      : err?.message ?? t('admin.users.updateError')
  } finally {
    savingEdit.value = false
  }
}

// Per-boat slip-picker options: include vacant slips, plus any slip
// already held by this user (so an existing assignment stays selectable
// in its own dropdown). Slips picked for *another* of this user's boats
// in the current edit are filtered out per-picker via the boatId arg
// so the same slip can't be saved twice in one submit.
function pickerFor(boatId: string) {
  const currentUserId = detailUser.value?.id ?? ''
  const otherPicked = new Set<string>()
  for (const [bid, sel] of Object.entries(editBoatSlips.value)) {
    if (bid !== boatId && sel.slip_id) otherPicked.add(sel.slip_id)
  }
  return sortBySlip(
    slipOptions.value.filter((s) => {
      if (otherPicked.has(s.id)) return false
      return !s.occupant_id || s.occupant_id === currentUserId
    }),
  )
}

function slipOptionsFor(boatId: string) {
  const current = getBoatSlip(boatId).slip_id
  const firstLabel = current ? t('admin.users.unassignedSlip') : t('admin.users.addSlip')
  return [
    { value: '', label: firstLabel },
    ...pickerFor(boatId).map((s) => ({
      value: s.id,
      label: (s.section ? s.section + ' ' : '') + s.number,
    })),
  ]
}

const assignmentTypeOptions = computed(() => [
  { value: 'permanent', label: t('admin.users.spotPermanent') },
  { value: 'seasonal', label: t('admin.users.spotSeasonal') },
])

// --- Create user modal ---
const showCreateModal = ref(false)
const createError = ref<string | null>(null)
const blankForm = (): CreateBody & { roles: string[] } => ({
  email: '',
  first_name: '',
  last_name: '',
  phone: '',
  address_line: '',
  postal_code: '',
  city: '',
  is_local: false,
  roles: [],
})
const createForm = reactive<CreateBody & { roles: string[] }>(blankForm())

async function openCreateModal() {
  if (!(await ensureFreshTotp())) return
  Object.assign(createForm, blankForm())
  createError.value = null
  showCreateModal.value = true
}

function toggleCreateRole(role: string) {
  const idx = createForm.roles.indexOf(role)
  if (idx >= 0) createForm.roles.splice(idx, 1)
  else createForm.roles.push(role)
}

const { mutate: createUser, isPending: creating } = useMutation({
  mutationFn: async (body: CreateBody) =>
    unwrap(await client.POST('/api/v1/admin/users', { body })),
  onSuccess: () => {
    showCreateModal.value = false
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  },
  onError: (err: any) => {
    createError.value = err?.message ?? t('admin.users.createError')
  },
})

function submitCreate() {
  createError.value = null
  createUser({ ...createForm })
}

// --- CSV export ---
const exporting = ref(false)
async function exportUsersCSV() {
  if (exporting.value) return
  exporting.value = true
  try {
    const res = await fetch('/api/v1/admin/users/export.csv', {
      credentials: 'include',
    })
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const blob = await res.blob()
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    const today = new Date().toISOString().slice(0, 10)
    a.download = `users_${today}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
  } catch (err) {
    console.error('user CSV export failed', err)
  } finally {
    exporting.value = false
  }
}

// --- CSV import modal ---
const showImportModal = ref(false)
const importFile = ref<File | null>(null)
const importResult = ref<{ created: number; total: number; rows: ImportRow[] } | null>(null)
const importError = ref<string | null>(null)
const importing = ref(false)

async function openImportModal() {
  if (!(await ensureFreshTotp())) return
  importFile.value = null
  importResult.value = null
  importError.value = null
  showImportModal.value = true
}

function handleFileChange(files: FileList | null) {
  importFile.value = files?.[0] ?? null
}

async function submitImport() {
  if (!importFile.value) return
  importError.value = null
  importing.value = true
  try {
    const fd = new FormData()
    fd.append('file', importFile.value)
    const res = await totpAwareFetch('/api/v1/admin/users/import', {
      method: 'POST',
      credentials: 'include',
      body: fd,
    })
    // totpAwareFetch already redirected on a lapsed admin window and
    // re-prompted + retried on a stale step-up; a lingering 403 means
    // the user dismissed the re-prompt.
    if (res.status === 403) {
      importError.value = t('admin.users.importFreshRequired')
      return
    }
    if (!res.ok) {
      const body = await res.json().catch(() => null)
      throw new Error(body?.error ?? `HTTP ${res.status}`)
    }
    importResult.value = await res.json()
    queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
  } catch (e: any) {
    importError.value = e?.message ?? t('admin.users.importError')
  } finally {
    importing.value = false
  }
}

// --- Harbor share import (BRY-139) ---
const showHarborShareImport = ref(false)

async function openHarborShareImport() {
  if (!(await ensureFreshTotp())) return
  showHarborShareImport.value = true
}

function harborSharesImported() {
  queryClient.invalidateQueries({ queryKey: ['admin', 'users'] })
}
</script>

<template>
  <div>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h1 class="text-2xl font-bold text-gray-900">{{ t('admin.sidebar.users') }}</h1>
      <div class="flex flex-wrap items-center gap-2">
        <label class="sr-only" for="user-search">{{ t('admin.users.searchPlaceholder') }}</label>
        <Input
          id="user-search"
          v-model="searchInput"
          type="search"
          :placeholder="t('admin.users.searchPlaceholder')"
          @update:model-value="onSearchInput"
        />
        <DockFilter
          id="member-dock-filter"
          v-model="dockFilter"
          :options="dockOptions"
          @update:model-value="onDockFilterChange"
        />
        <SpotFilter
          id="member-spot-filter"
          v-model="spotFilter"
          @update:model-value="onSpotFilterChange"
        />
        <HarborShareFilter
          id="member-harbor-share-filter"
          v-model="harborShareFilter"
          @update:model-value="onHarborShareFilterChange"
        />
        <NotesFilter
          v-if="auth.hasRole('admin')"
          id="member-notes-filter"
          v-model="notesFilter"
          @update:model-value="onNotesFilterChange"
        />
        <select
          id="member-status-filter"
          v-model="statusFilter"
          class="min-h-11 rounded-md border-gray-300 py-1.5 text-sm text-gray-700 focus:border-brand-500 focus:ring-brand-500 md:min-h-0"
          @change="onStatusFilterChange"
        >
          <option value="">{{ t('admin.users.statusActive') }}</option>
          <option value="deactivated">{{ t('admin.users.statusDeactivated') }}</option>
          <option value="all">{{ t('admin.users.statusAll') }}</option>
          <option value="applicant">{{ t('admin.users.statusApplicant') }}</option>
          <option value="new_this_year">{{ t('admin.users.statusNewThisYear') }}</option>
        </select>
        <ColumnSelector
          :columns="ALL_COLUMNS"
          v-model="visibleColumns"
        />
        <button
          class="inline-flex items-center gap-1 rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700"
          @click="openCreateModal"
        >
          <UserPlus class="h-4 w-4" /> {{ t('admin.users.addButton') }}
        </button>
        <button
          v-if="auth.hasRole('admin')"
          class="inline-flex items-center gap-1 rounded-md bg-white px-3 py-1.5 text-sm font-semibold text-gray-700 ring-1 ring-gray-300 hover:bg-gray-50"
          @click="openImportModal"
        >
          <Upload class="h-4 w-4" /> {{ t('admin.users.importButton') }}
        </button>
        <button
          v-if="auth.hasRole('admin')"
          data-testid="harbor-share-import-open"
          class="inline-flex items-center gap-1 rounded-md bg-white px-3 py-1.5 text-sm font-semibold text-gray-700 ring-1 ring-gray-300 hover:bg-gray-50"
          @click="openHarborShareImport"
        >
          <Upload class="h-4 w-4" /> {{ t('admin.users.harborShareImport.button') }}
        </button>
        <button
          v-if="auth.hasRole('admin')"
          class="inline-flex items-center gap-1 rounded-md bg-white px-3 py-1.5 text-sm font-semibold text-gray-700 ring-1 ring-gray-300 hover:bg-gray-50 disabled:opacity-60"
          :disabled="exporting"
          @click="exportUsersCSV"
        >
          <Download class="h-4 w-4" /> {{ exporting ? t('common.loading') : t('admin.users.exportButton') }}
        </button>
      </div>
    </div>

    <div v-if="isLoading" class="mt-6 text-gray-500">{{ t('common.loading') }}...</div>
    <div v-else-if="isError" class="mt-6 rounded-md bg-red-50 p-3 text-sm text-red-800">{{ t('admin.users.loadError') }}</div>

    <div v-else class="mt-4 overflow-x-auto">
      <p class="mb-2 text-xs text-gray-500">
        {{ t('admin.users.showing', { from: pageStart, to: pageEnd, total: totalCount }) }}
      </p>
      <div
        v-if="selectedIds.size > 0"
        class="mb-2 flex flex-wrap items-center gap-3 rounded-md border border-brand-200 bg-brand-50 px-3 py-2 text-sm"
      >
        <span class="font-medium text-brand-900">
          {{ t('admin.users.selectedCount', { n: selectedIds.size }) }}
        </span>
        <button
          v-if="totalCount > selectedIds.size && totalCount > users.length"
          type="button"
          class="text-xs text-brand-700 underline hover:text-brand-900"
          @click="selectAllFiltered"
        >
          {{ t('admin.users.selectAllFiltered', { total: totalCount }) }}
        </button>
        <button
          type="button"
          class="text-xs text-gray-600 underline hover:text-gray-900"
          @click="clearSelection"
        >
          {{ t('admin.users.clearSelection') }}
        </button>
        <span class="ml-auto flex gap-2">
          <button
            v-if="auth.hasRole('admin') || auth.hasRole('treasurer')"
            type="button"
            class="inline-flex items-center gap-1 rounded-md bg-brand-600 px-3 py-1 text-xs font-semibold text-white hover:bg-brand-700"
            @click="openBulkInvoices"
          >
            <Receipt class="h-3.5 w-3.5" />
            {{ t('admin.users.generateFakturas') }}
          </button>
        </span>
      </div>
      <table class="min-w-full divide-y divide-gray-200">
        <thead class="bg-gray-50">
          <tr>
            <th scope="col" class="w-8 px-2 py-3 text-center">
              <Checkbox
                :model-value="allOnPageSelected"
                :indeterminate="someOnPageSelected"
                @update:model-value="togglePage"
              />
            </th>
            <th scope="col" class="w-12 px-3 py-3 text-right text-xs font-medium uppercase tracking-wider text-gray-500">#</th>
            <SortableTh v-if="visible.has('first_name')" :active="sortField === 'first_name'" :dir="sortDir" @click="setSort('first_name')">{{ t('admin.users.firstName') }}</SortableTh>
            <SortableTh v-if="visible.has('last_name')" :active="sortField === 'last_name'" :dir="sortDir" @click="setSort('last_name')">{{ t('admin.users.lastName') }}</SortableTh>
            <SortableTh v-if="visible.has('email')" :active="sortField === 'email'" :dir="sortDir" @click="setSort('email')">{{ t('admin.users.email') }}</SortableTh>
            <SortableTh v-if="visible.has('phone')" :active="sortField === 'phone'" :dir="sortDir" @click="setSort('phone')">{{ t('admin.users.phone') }}</SortableTh>
            <SortableTh v-if="visible.has('slip')" :active="sortField === 'slip'" :dir="sortDir" @click="setSort('slip')">{{ t('admin.users.spot') }}</SortableTh>
            <th v-if="visible.has('boat')" scope="col" class="px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-gray-500">{{ t('admin.columns.boat') }}</th>
            <SortableTh v-if="visible.has('membership')" :active="sortField === 'membership'" :dir="sortDir" @click="setSort('membership')">{{ t('admin.columns.membership') }}</SortableTh>
            <SortableTh v-if="visible.has('slip_fee')" :active="sortField === 'slip_fee'" :dir="sortDir" @click="setSort('slip_fee')">{{ t('admin.columns.slipFee') }}</SortableTh>
            <SortableTh v-if="visible.has('harbor_share')" :active="sortField === 'harbor_share'" :dir="sortDir" @click="setSort('harbor_share')">{{ t('admin.columns.harborShare') }}</SortableTh>
            <SortableTh v-if="visible.has('member_since')" :active="sortField === 'member_since'" :dir="sortDir" @click="setSort('member_since')">{{ t('admin.columns.memberSince') }}</SortableTh>
            <th v-if="visible.has('notes')" scope="col" class="px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-gray-500">{{ t('admin.columns.notes') }}</th>
            <th v-if="visible.has('roles')" scope="col" class="px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-gray-500">{{ t('admin.users.roles') }}</th>
            <th scope="col" class="px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-gray-500">{{ t('common.actions') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-gray-200 bg-white">
          <tr
            v-for="(user, index) in users"
            :key="user.id"
            class="cursor-pointer hover:bg-gray-50"
            :class="{ 'bg-brand-50/50': selectedIds.has(user.id) }"
            @click="openDetail(user)"
          >
            <td class="px-2 py-3 text-center" @click.stop>
              <input
                type="checkbox"
                :checked="selectedIds.has(user.id)"
                class="h-4 w-4 rounded border-gray-300 text-brand-600 focus:ring-1 focus:ring-brand-500"
                @click="onUserCheckboxClick(index, $event)"
              />
            </td>
            <td class="whitespace-nowrap px-3 py-3 text-right text-xs text-gray-400 tabular-nums">{{ offset + index + 1 }}</td>
            <td v-if="visible.has('first_name')" class="px-4 py-3 text-sm font-medium text-gray-900">
              <span class="whitespace-nowrap">
                {{ user.first_name || formatName(user) }}
                <span
                  v-if="user.deactivated_at"
                  class="ml-1 inline-flex items-center rounded-full bg-gray-100 px-2 py-0.5 text-xs font-medium text-gray-600"
                >{{ t('admin.users.deactivatedBadge') }}</span>
                <span
                  v-if="user.membership_ends_on && !user.deactivated_at"
                  class="ml-1 inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800"
                  data-testid="cancelled-badge"
                >{{ t('admin.users.cancelledBadge') }} {{ formatDate(user.membership_ends_on, locale) }}</span>
              </span>
              <!-- Its own line, wrapping inside a capped width, so the long
                   label never widens the row on a phone. -->
              <span
                v-if="user.rejoin_blocked"
                class="mt-1 block w-fit max-w-[10rem] rounded-md bg-red-100 px-2 py-0.5 text-xs font-medium leading-snug text-red-800"
                data-testid="rejoin-blocked-badge"
              >{{ t('admin.users.rejoinBlockedBadge') }}</span>
            </td>
            <td v-if="visible.has('last_name')" class="whitespace-nowrap px-4 py-3 text-sm font-medium text-gray-900">{{ user.last_name }}</td>
            <td v-if="visible.has('email')" class="whitespace-nowrap px-4 py-3 text-sm text-gray-500">
              {{ user.email }}
              <DeliveryStatusBadge
                v-if="emailBounce(user.id)"
                class="ml-1.5"
                :status="emailBounce(user.id)!.status"
                :label="bounceBadgeLabel(emailBounce(user.id)!)"
                :title="t('admin.users.emailBounce.badgeTitle')"
              />
            </td>
            <td v-if="visible.has('phone')" class="whitespace-nowrap px-4 py-3 text-sm text-gray-500">{{ user.phone }}</td>
            <td v-if="visible.has('slip')" class="whitespace-nowrap px-4 py-3 text-sm">
              <template v-if="user.slip_id">
                <SlipCell :section="user.slip_section" :number="user.slip_number" />
                <span
                  :class="[
                    'ml-1 rounded-full px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide',
                    user.slip_assignment_type === 'seasonal'
                      ? 'bg-amber-100 text-amber-800'
                      : 'bg-emerald-100 text-emerald-800',
                  ]"
                >{{ t('admin.users.spot' + (user.slip_assignment_type === 'seasonal' ? 'Seasonal' : 'Permanent')) }}</span>
                <span
                  v-if="((user as any).slips?.length ?? 0) > 1"
                  class="ml-1 rounded-full bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-700"
                  :title="(user as any).slips?.map((s: any) => (s.slip_section ? s.slip_section + ' ' : '') + s.slip_number).join(', ')"
                >+{{ ((user as any).slips?.length ?? 1) - 1 }}</span>
              </template>
              <SlipCell v-else />
            </td>
            <td v-if="visible.has('boat')" class="whitespace-nowrap px-4 py-3 text-sm text-gray-700">
              <template v-if="((user as any).boats?.length ?? 0) > 0">
                <span
                  v-for="(b, bi) in ((user as any).boats as Array<{ name?: string; manufacturer?: string; model?: string; length_m?: number; beam_m?: number }>)"
                  :key="bi"
                  class="block leading-tight"
                >
                  <span class="font-medium">{{ [b.manufacturer, b.model].filter(Boolean).join(' ') || b.name || '—' }}</span>
                  <span v-if="b.length_m || b.beam_m" class="ml-1 text-[11px] text-gray-500">
                    {{ b.length_m ? b.length_m + 'm' : '' }}{{ b.length_m && b.beam_m ? ' × ' : '' }}{{ b.beam_m ? b.beam_m + 'm' : '' }}
                  </span>
                </span>
              </template>
              <span v-else class="text-xs text-gray-300">—</span>
            </td>
            <td v-if="visible.has('membership')" class="whitespace-nowrap px-4 py-3 text-sm">
              <InvoiceStatusChip
                :state="((user as any).membership_status ?? '') as InvoiceState"
                :label="t('admin.columns.membership')"
              />
            </td>
            <td v-if="visible.has('slip_fee')" class="whitespace-nowrap px-4 py-3 text-sm">
              <InvoiceStatusChip
                :state="((user as any).slip_fee_status ?? '') as InvoiceState"
                :label="t('admin.columns.slipFee')"
              />
            </td>
            <td v-if="visible.has('harbor_share')" class="whitespace-nowrap px-4 py-3 text-sm text-gray-700">
              {{ harborShareLabel(user) || '—' }}
            </td>
            <td v-if="visible.has('member_since')" class="whitespace-nowrap px-4 py-3 text-sm text-gray-700" data-testid="member-since-cell">
              {{ user.member_since ? formatDate(user.member_since, locale) : '—' }}
            </td>
            <td v-if="visible.has('notes')" class="px-4 py-3 text-sm text-gray-700">
              <span
                v-if="user.admin_notes"
                class="block max-w-[14rem] truncate"
                :title="user.admin_notes"
              >{{ user.admin_notes }}</span>
              <span v-else class="text-xs text-gray-300">—</span>
            </td>
            <td v-if="visible.has('roles')" class="px-4 py-3 text-sm" @click.stop>
              <template v-if="editingRoles[user.id]">
                <div class="flex flex-wrap gap-1">
                  <button
                    v-for="role in allRoles"
                    :key="role"
                    :class="[
                      'rounded-full px-2 py-0.5 text-xs font-medium transition',
                      editingRoles[user.id].includes(role)
                        ? 'bg-brand-600 text-white'
                        : 'bg-gray-100 text-gray-600 hover:bg-gray-200',
                    ]"
                    @click="toggleRole(user.id, role)"
                  >
                    {{ roleLabel(role) }}
                  </button>
                </div>
                <div class="mt-1 flex gap-1">
                  <button class="text-xs text-brand-600 hover:underline" @click="updateRoles({ userId: user.id, roles: editingRoles[user.id] })">{{ t('common.save') }}</button>
                  <button class="text-xs text-gray-500 hover:underline" @click="cancelEditRoles(user.id)">{{ t('common.cancel') }}</button>
                </div>
              </template>
              <template v-else>
                <div class="flex flex-wrap gap-1">
                  <span
                    v-for="role in user.roles"
                    :key="role"
                    :class="['rounded-full px-2 py-0.5 text-xs font-medium cursor-pointer', roleBadgeClass(role)]"
                    @click="startEditRoles(user)"
                  >
                    {{ roleLabel(role) }}
                  </span>
                </div>
              </template>
            </td>
            <td class="whitespace-nowrap px-4 py-3 text-sm" @click.stop>
              <div class="flex items-center gap-3">
                <button v-if="canManage(user)" class="text-gray-500 hover:text-brand-700" :title="t('common.edit')" @click="openEditDirect(user)">
                  <Pencil class="h-4 w-4" />
                </button>
                <template v-if="canManage(user)">
                  <button
                    v-if="!user.deactivated_at"
                    class="text-gray-500 hover:text-red-700"
                    :title="t('admin.users.deactivate')"
                    @click="deactivateUser(user.id)"
                  >
                    <Ban class="h-4 w-4" />
                  </button>
                  <button
                    v-else
                    class="text-gray-500 hover:text-emerald-700"
                    :title="t('admin.users.reactivate')"
                    @click="reactivateUser(user.id)"
                  >
                    <RotateCcw class="h-4 w-4" />
                  </button>
                </template>
              </div>
            </td>
          </tr>
        </tbody>
      </table>

      <div v-if="totalCount > PAGE_SIZE" class="mt-3 flex items-center justify-between text-sm text-gray-600">
        <span>{{ t('admin.users.showing', { from: pageStart, to: pageEnd, total: totalCount }) }}</span>
        <div class="flex gap-2">
          <button
            class="rounded-md px-3 py-1 ring-1 ring-gray-300 hover:bg-gray-50 disabled:opacity-40"
            :disabled="!hasPrev"
            @click="prevPage"
          >{{ t('common.previous') }}</button>
          <button
            class="rounded-md px-3 py-1 ring-1 ring-gray-300 hover:bg-gray-50 disabled:opacity-40"
            :disabled="!hasNext"
            @click="nextPage"
          >{{ t('common.next') }}</button>
        </div>
      </div>
    </div>

    <!-- Detail / edit modal -->
    <div
      v-if="detailUser"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      v-backdrop-close="closeDetail"
    >
      <div class="max-h-[90vh] w-full max-w-lg overflow-y-auto rounded-lg bg-white p-5 shadow-xl">
        <div class="mb-3 flex items-center justify-between">
          <h2 class="text-lg font-semibold text-gray-900">
            {{ detailEditing ? t('admin.users.editTitle') : formatName(detailUser) || detailUser.email }}
          </h2>
          <button class="text-gray-400 hover:text-gray-600" @click="closeDetail">
            <X class="h-5 w-5" />
          </button>
        </div>

        <!-- View mode -->
        <div v-if="!detailEditing" class="space-y-2 text-sm">
          <dl class="grid grid-cols-3 gap-x-3 gap-y-2">
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.firstName') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.first_name || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.lastName') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.last_name || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.email') }}</dt>
            <dd class="col-span-2 break-all text-gray-900">{{ detailUser.email }}</dd>
            <dd
              v-if="detailBounce"
              class="col-span-3 rounded-md bg-red-50 px-2 py-1.5 text-xs text-red-800 ring-1 ring-inset ring-red-200"
              role="alert"
              data-testid="email-bounce-alert"
            >
              {{ bounceAlert(detailBounce) }}
            </dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.phone') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.phone || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.address') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.address_line || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.postal') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.postal_code || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.city') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.city || '—' }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.isLocal') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ detailUser.is_local ? t('common.yes') : t('common.no') }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.columns.harborShare') }}</dt>
            <dd class="col-span-2 text-gray-900">{{ harborShareLabel(detailUser) || t('common.no') }}</dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.columns.memberSince') }}</dt>
            <dd class="col-span-2 text-gray-900" data-testid="detail-member-since">{{ detailUser.member_since ? formatDate(detailUser.member_since, locale) : '—' }}</dd>
            <template v-if="detailUser.admin_notes">
              <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.adminNotes') }}</dt>
              <dd class="col-span-2 whitespace-pre-wrap rounded-md bg-amber-50 px-2 py-1 text-gray-900">{{ detailUser.admin_notes }}</dd>
            </template>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.spots') }}</dt>
            <dd class="col-span-2 text-gray-900">
              <template v-if="(detailUser as any).slips?.length">
                <span
                  v-for="s in (detailUser as any).slips"
                  :key="s.slip_id"
                  class="mr-1.5 inline-flex items-center gap-1 rounded-full bg-gray-100 px-2 py-0.5 text-xs"
                >
                  <span class="font-mono">{{ (s.slip_section ? s.slip_section + ' ' : '') + s.slip_number }}</span>
                  <span class="text-gray-500">({{ t('admin.users.spot' + (s.assignment_type === 'seasonal' ? 'Seasonal' : 'Permanent')) }})</span>
                </span>
              </template>
              <template v-else-if="detailUser.slip_id">
                {{ detailUser.slip_section ? detailUser.slip_section + ' ' : '' }}{{ detailUser.slip_number }}
                <span class="ml-1 text-xs text-gray-500">({{ t('admin.users.spot' + (detailUser.slip_assignment_type === 'seasonal' ? 'Seasonal' : 'Permanent')) }})</span>
              </template>
              <span v-else>—</span>
            </dd>
            <dt class="text-xs font-medium text-gray-500">{{ t('admin.users.roles') }}</dt>
            <dd class="col-span-2 flex flex-wrap gap-1">
              <span v-for="role in detailUser.roles" :key="role" :class="['rounded-full px-2 py-0.5 text-xs font-medium', roleBadgeClass(role)]">{{ roleLabel(role) }}</span>
              <span v-if="!detailUser.roles?.length" class="text-gray-500">—</span>
            </dd>
          </dl>

          <!-- Shown for former members, where it applies, and whenever the
               mark is set so it can always be cleared. -->
          <div
            v-if="canManage(detailUser) && (detailUser.deactivated_at || detailUser.rejoin_blocked)"
            class="mt-3 rounded-md border border-gray-200 bg-gray-50 px-3 py-2"
            data-testid="rejoin-blocked-control"
          >
            <label class="flex min-h-11 cursor-pointer items-center gap-2 text-sm font-medium text-gray-800 md:min-h-0">
              <input
                type="checkbox"
                class="h-4 w-4 rounded border-gray-300 text-brand-600 focus:ring-1 focus:ring-brand-500"
                :checked="!!detailUser.rejoin_blocked"
                :disabled="rejoinSaving"
                aria-describedby="rejoin-blocked-hint"
                data-testid="rejoin-blocked-checkbox"
                @change="onRejoinBlockedChange"
              />
              {{ t('admin.users.rejoinBlocked') }}
            </label>
            <p id="rejoin-blocked-hint" class="mt-1 text-xs text-gray-600">{{ t('admin.users.rejoinBlockedHint') }}</p>
          </div>

          <!-- Boats (read-only) -->
          <div class="mt-4">
            <h3 class="mb-1 text-xs font-medium uppercase tracking-wide text-gray-500">{{ t('admin.users.boats') }}</h3>
            <p v-if="boatsLoading" class="text-xs text-gray-500">{{ t('common.loading') }}</p>
            <p v-else-if="userBoatsError" class="rounded-md bg-red-50 px-2 py-1 text-xs text-red-700">
              {{ t('admin.users.boatLoadError') }}: {{ userBoatsError }}
            </p>
            <p v-else-if="!userBoats.length" class="text-xs text-gray-500">—</p>
            <div v-else class="space-y-1.5">
              <BoatCard
                v-for="b in userBoats"
                :key="b.id"
                :boat="b"
                compact
              />
            </div>
          </div>

          <MemberFakturaHistory v-if="showFakturaHistory" :user-id="detailUser.id" class="mt-4" />

          <div class="flex justify-end gap-2 pt-3">
            <button class="rounded-md px-3 py-1.5 text-sm text-gray-600 hover:bg-gray-100" @click="closeDetail">{{ t('common.close') }}</button>
            <button
              class="inline-flex items-center gap-1 rounded-md border border-gray-300 px-3 py-1.5 text-sm font-medium text-gray-700 hover:bg-gray-50"
              :title="t('admin.payLink.title')"
              @click="copyUserPayLink(detailUser.id)"
            >
              <Link2 class="h-4 w-4" /> {{ t('admin.users.copyPayLink') }}
            </button>
            <button
              v-if="canManage(detailUser)"
              class="inline-flex items-center gap-1 rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700"
              @click="startDetailEdit"
            >
              <Pencil class="h-4 w-4" /> {{ t('common.edit') }}
            </button>
          </div>
        </div>

        <!-- Edit mode -->
        <form v-else class="space-y-3" @submit.prevent="submitEdit">
          <div>
            <label class="block text-xs font-medium text-gray-700" for="ed-email">{{ t('admin.users.email') }}</label>
            <div class="mt-1">
              <Input id="ed-email" v-model="editForm.email" type="email" />
            </div>
            <p
              v-if="detailBounce"
              class="mt-1.5 rounded-md bg-red-50 px-2 py-1.5 text-xs text-red-800 ring-1 ring-inset ring-red-200"
              role="alert"
              data-testid="email-bounce-alert"
            >
              {{ bounceAlert(detailBounce) }}
            </p>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <div>
              <label class="block text-xs font-medium text-gray-700" for="ed-first">{{ t('admin.users.firstName') }}</label>
              <div class="mt-1">
                <Input id="ed-first" v-model="editForm.first_name" type="text" />
              </div>
            </div>
            <div>
              <label class="block text-xs font-medium text-gray-700" for="ed-last">{{ t('admin.users.lastName') }}</label>
              <div class="mt-1">
                <Input id="ed-last" v-model="editForm.last_name" type="text" />
              </div>
            </div>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <div>
              <label class="block text-xs font-medium text-gray-700" for="ed-phone">{{ t('admin.users.phone') }}</label>
              <div class="mt-1">
                <Input id="ed-phone" v-model="editForm.phone" type="tel" />
              </div>
            </div>
            <div class="flex items-end gap-1 pb-1">
              <Checkbox v-model="editForm.is_local">{{ t('admin.users.isLocal') }}</Checkbox>
            </div>
          </div>
          <div>
            <label class="block text-xs font-medium text-gray-700" for="ed-addr">{{ t('admin.users.address') }}</label>
            <div class="mt-1">
              <Input id="ed-addr" v-model="editForm.address_line" type="text" />
            </div>
          </div>
          <div class="grid grid-cols-3 gap-2">
            <div class="col-span-1">
              <label class="block text-xs font-medium text-gray-700" for="ed-postal">{{ t('admin.users.postal') }}</label>
              <div class="mt-1">
                <Input id="ed-postal" v-model="editForm.postal_code" type="text" />
              </div>
            </div>
            <div class="col-span-2">
              <label class="block text-xs font-medium text-gray-700" for="ed-city">{{ t('admin.users.city') }}</label>
              <div class="mt-1">
                <Input id="ed-city" v-model="editForm.city" type="text" />
              </div>
            </div>
          </div>
          <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
            <div class="flex min-h-11 items-end pb-1 md:min-h-0">
              <Checkbox
                :model-value="!!editForm.harbor_share_owner"
                @update:model-value="setEditHarborShareOwner"
              >{{ t('admin.users.harborShareOwner') }}</Checkbox>
            </div>
            <div>
              <label class="block text-xs font-medium text-gray-700" for="ed-harbor-share-paid-on">
                {{ t('admin.users.harborSharePaidOn') }}
                <span class="ml-1 font-normal text-gray-400">({{ t('admin.users.harborSharePaidOnHint') }})</span>
              </label>
              <div class="mt-1 flex items-start gap-2">
                <DateInput
                  id="ed-harbor-share-paid-on"
                  v-model="editForm.harbor_share_paid_on"
                  class="flex-1"
                  :disabled="!editForm.harbor_share_owner"
                />
                <button
                  type="button"
                  class="min-h-11 rounded-md px-2 text-xs text-gray-600 hover:bg-gray-100 disabled:cursor-not-allowed disabled:opacity-50 md:min-h-0 md:py-1.5"
                  :disabled="!editForm.harbor_share_owner || !editForm.harbor_share_paid_on"
                  @click="editForm.harbor_share_paid_on = ''"
                >{{ t('admin.users.harborShareClearDate') }}</button>
              </div>
            </div>
          </div>
          <div>
            <span class="block text-xs font-medium text-gray-700">{{ t('admin.users.roles') }}</span>
            <div class="mt-1 flex flex-wrap gap-1">
              <button
                v-for="role in allRoles"
                :key="role"
                type="button"
                :class="[
                  'rounded-full px-2 py-0.5 text-xs font-medium transition',
                  editRoles.includes(role)
                    ? 'bg-brand-600 text-white'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200',
                ]"
                @click="toggleEditRole(role)"
              >{{ roleLabel(role) }}</button>
            </div>
          </div>
          <div>
            <label class="block text-xs font-medium text-gray-700" for="ed-notes">
              {{ t('admin.users.adminNotes') }}
              <span class="ml-1 font-normal text-gray-400">({{ t('admin.users.adminNotesHint') }})</span>
            </label>
            <div class="mt-1">
              <Textarea
                id="ed-notes"
                v-model="editForm.admin_notes"
                :rows="3"
                :placeholder="t('admin.users.adminNotesPlaceholder')"
              />
            </div>
          </div>
          <!-- Boats (admin-only) — uses the same BoatForm/BoatCard as the
               member portal so the UI is mirrored. The admin variant
               passes show-approve so the form exposes the "approve
               measurements" toggle. -->
          <div v-if="auth.hasRole('admin')" class="rounded-md border border-gray-200 p-3">
            <div class="mb-2 flex items-center justify-between">
              <span class="text-xs font-medium uppercase tracking-wide text-gray-500">{{ t('admin.users.boats') }}</span>
              <button
                v-if="editingBoatId === null"
                type="button"
                class="text-xs font-medium text-brand-600 hover:underline"
                @click="startAddBoat"
              >
                + {{ t('admin.users.addBoat') }}
              </button>
            </div>

            <div v-if="editingBoatId" class="rounded-md border border-brand-200 bg-brand-50/40 p-3">
              <BoatForm
                :initial="editingBoat ?? undefined"
                :editing="editingBoatId !== 'new'"
                :confirmed="editingBoat?.measurements_confirmed"
                :saving="boatSaving"
                :error="boatError"
                show-approve
                @submit="saveBoat"
                @cancel="cancelBoatEdit"
              />
            </div>

            <div v-if="!editingBoatId && userBoats.length" class="space-y-1.5">
              <BoatCard
                v-for="b in userBoats"
                :key="b.id"
                :boat="b"
                actions
                compact
                hide-slip
                @edit="(eb) => startEditBoat(eb as UserBoat)"
                @delete="deleteBoat"
              >
                <template #slip>
                  <div class="mt-2 flex items-center gap-1.5 border-t border-gray-100 pt-1.5">
                    <span class="text-xs font-medium text-gray-500">{{ t('admin.users.spots') }}:</span>
                    <div class="flex-1">
                      <Select
                        :model-value="getBoatSlip(b.id).slip_id"
                        :options="slipOptionsFor(b.id)"
                        :disabled="slipsLoading"
                        width="full"
                        @update:model-value="(v: string | null) => setBoatSlipId(b.id, v ?? '')"
                      />
                    </div>
                    <Select
                      :model-value="getBoatSlip(b.id).assignment_type"
                      :options="assignmentTypeOptions"
                      :disabled="!getBoatSlip(b.id).slip_id"
                      width="content"
                      @update:model-value="(v: string | null) => setBoatSlipType(b.id, (v ?? 'permanent') as 'permanent' | 'seasonal')"
                    />
                  </div>
                </template>
              </BoatCard>
            </div>
            <p v-else-if="!editingBoatId" class="text-xs italic text-gray-500">{{ t('admin.users.noBoats') }}</p>
          </div>

          <p v-if="detailError" class="rounded-md bg-red-50 px-2 py-1 text-xs text-red-700">{{ detailError }}</p>
          <div class="flex justify-end gap-2 pt-1">
            <button type="button" class="rounded-md px-3 py-1.5 text-sm text-gray-600 hover:bg-gray-100" @click="detailEditing = false">{{ t('common.cancel') }}</button>
            <button type="submit" :disabled="savingEdit" class="rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50">
              {{ savingEdit ? t('common.loading') : t('common.save') }}
            </button>
          </div>
        </form>
      </div>
    </div>

    <!-- Create user modal -->
    <div
      v-if="showCreateModal"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      v-backdrop-close="() => (showCreateModal = false)"
    >
      <div class="w-full max-w-md rounded-lg bg-white p-5 shadow-xl">
        <div class="mb-3 flex items-center justify-between">
          <h2 class="text-lg font-semibold text-gray-900">{{ t('admin.users.addTitle') }}</h2>
          <button class="text-gray-400 hover:text-gray-600" @click="showCreateModal = false">
            <X class="h-5 w-5" />
          </button>
        </div>
        <form class="space-y-3" @submit.prevent="submitCreate">
          <div>
            <label class="block text-xs font-medium text-gray-700" for="cu-email">{{ t('admin.users.email') }} *</label>
            <div class="mt-1">
              <Input id="cu-email" v-model="createForm.email" type="email" />
            </div>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <div>
              <label class="block text-xs font-medium text-gray-700" for="cu-first">{{ t('admin.users.firstName') }} *</label>
              <div class="mt-1">
                <Input id="cu-first" v-model="createForm.first_name" type="text" />
              </div>
            </div>
            <div>
              <label class="block text-xs font-medium text-gray-700" for="cu-last">{{ t('admin.users.lastName') }}</label>
              <div class="mt-1">
                <Input id="cu-last" v-model="createForm.last_name" type="text" />
              </div>
            </div>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <div>
              <label class="block text-xs font-medium text-gray-700" for="cu-phone">{{ t('admin.users.phone') }}</label>
              <div class="mt-1">
                <Input id="cu-phone" v-model="createForm.phone" type="tel" />
              </div>
            </div>
            <div class="flex items-end gap-1 pb-1">
              <Checkbox v-model="createForm.is_local">{{ t('admin.users.isLocal') }}</Checkbox>
            </div>
          </div>
          <div>
            <label class="block text-xs font-medium text-gray-700" for="cu-addr">{{ t('admin.users.address') }}</label>
            <div class="mt-1">
              <Input id="cu-addr" v-model="createForm.address_line" type="text" />
            </div>
          </div>
          <div class="grid grid-cols-3 gap-2">
            <div class="col-span-1">
              <label class="block text-xs font-medium text-gray-700" for="cu-postal">{{ t('admin.users.postal') }}</label>
              <div class="mt-1">
                <Input id="cu-postal" v-model="createForm.postal_code" type="text" />
              </div>
            </div>
            <div class="col-span-2">
              <label class="block text-xs font-medium text-gray-700" for="cu-city">{{ t('admin.users.city') }}</label>
              <div class="mt-1">
                <Input id="cu-city" v-model="createForm.city" type="text" />
              </div>
            </div>
          </div>
          <div>
            <span class="block text-xs font-medium text-gray-700">{{ t('admin.users.roles') }}</span>
            <div class="mt-1 flex flex-wrap gap-1">
              <button
                v-for="role in allRoles"
                :key="role"
                type="button"
                :class="[
                  'rounded-full px-2 py-0.5 text-xs font-medium transition',
                  createForm.roles.includes(role)
                    ? 'bg-brand-600 text-white'
                    : 'bg-gray-100 text-gray-600 hover:bg-gray-200',
                ]"
                @click="toggleCreateRole(role)"
              >
                {{ roleLabel(role) }}
              </button>
            </div>
          </div>
          <p v-if="createError" class="rounded-md bg-red-50 px-2 py-1 text-xs text-red-700">{{ createError }}</p>
          <div class="flex justify-end gap-2 pt-1">
            <button type="button" class="rounded-md px-3 py-1.5 text-sm text-gray-600 hover:bg-gray-100" @click="showCreateModal = false">{{ t('common.cancel') }}</button>
            <button type="submit" :disabled="creating" class="rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50">
              {{ creating ? t('common.loading') : t('admin.users.addSubmit') }}
            </button>
          </div>
        </form>
      </div>
    </div>

    <!-- CSV import modal -->
    <div
      v-if="showImportModal"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      v-backdrop-close="() => (showImportModal = false)"
    >
      <div class="w-full max-w-2xl rounded-lg bg-white p-5 shadow-xl">
        <div class="mb-3 flex items-center justify-between">
          <h2 class="text-lg font-semibold text-gray-900">{{ t('admin.users.importTitle') }}</h2>
          <button class="text-gray-400 hover:text-gray-600" @click="showImportModal = false">
            <X class="h-5 w-5" />
          </button>
        </div>

        <div v-if="!importResult">
          <p class="text-sm text-gray-600">{{ t('admin.users.importDescription') }}</p>
          <pre class="mt-2 overflow-x-auto rounded bg-gray-50 p-2 text-xs text-gray-700">email,first_name,last_name,phone,address_line,postal_code,city,is_local,roles
ada@example.com,Ada,Lovelace,,,,,,member;board
grace@example.com,Grace,Hopper,+47 555 1234,,,,true,member</pre>
          <FileInput accept=".csv,text/csv" class="mt-3 block text-sm" @change="handleFileChange" />
          <p v-if="importError" class="mt-2 rounded-md bg-red-50 px-2 py-1 text-xs text-red-700">{{ importError }}</p>
          <div class="mt-3 flex justify-end gap-2">
            <button type="button" class="rounded-md px-3 py-1.5 text-sm text-gray-600 hover:bg-gray-100" @click="showImportModal = false">{{ t('common.cancel') }}</button>
            <button type="button" :disabled="!importFile || importing" class="rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50" @click="submitImport">
              {{ importing ? t('common.loading') : t('admin.users.importSubmit') }}
            </button>
          </div>
        </div>

        <div v-else>
          <p class="rounded-md bg-green-50 px-3 py-2 text-sm text-green-800">
            {{ t('admin.users.importSummary', { created: importResult.created, total: importResult.total }) }}
          </p>
          <div class="mt-3 max-h-80 overflow-y-auto">
            <table class="min-w-full text-xs">
              <thead class="bg-gray-50">
                <tr>
                  <th class="px-2 py-1 text-left font-medium text-gray-600">#</th>
                  <th class="px-2 py-1 text-left font-medium text-gray-600">{{ t('admin.users.email') }}</th>
                  <th class="px-2 py-1 text-left font-medium text-gray-600">{{ t('admin.users.importStatus') }}</th>
                  <th class="px-2 py-1 text-left font-medium text-gray-600">{{ t('admin.users.importDetail') }}</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-gray-100">
                <tr v-for="row in importResult.rows" :key="row.row">
                  <td class="px-2 py-1 text-gray-500">{{ row.row }}</td>
                  <td class="px-2 py-1 text-gray-700">{{ row.email }}</td>
                  <td class="px-2 py-1">
                    <span :class="{
                      'text-green-700': row.status === 'created',
                      'text-amber-700': row.status === 'skipped',
                      'text-red-700': row.status === 'error',
                    }">{{ row.status }}</span>
                  </td>
                  <td class="px-2 py-1 text-gray-500">{{ row.error }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="mt-3 flex justify-end">
            <button type="button" class="rounded-md bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700" @click="showImportModal = false">{{ t('common.close') }}</button>
          </div>
        </div>
      </div>
    </div>

    <HarborShareImportModal
      v-if="auth.hasRole('admin')"
      v-model:open="showHarborShareImport"
      @applied="harborSharesImported"
    />

    <BulkInvoicesModal
      v-if="showBulkInvoices"
      :user-ids="[...selectedIds]"
      :user-names-by-id="userNamesById"
      @close="closeBulkInvoices"
      @completed="bulkInvoicesCompleted"
    />
  </div>
</template>
