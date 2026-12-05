import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mountWithPlugins } from '@/test/test-utils'
import InboxView from '@/views/admin/InboxView.vue'

// dmarc-reports@ (BRY-713) is read-only: the reader shows no reply or
// archive button for it, while a board mailbox keeps both.
const thread = {
  thread_id: 't1',
  emails: [
    {
      id: 'e1',
      threadId: 't1',
      subject: 'Report domain: example.invalid',
      from: [{ name: '', email: 'noreply-dmarc@example.invalid' }],
      to: [{ name: '', email: 'dmarc-reports@example.invalid' }],
      preview: '',
      receivedAt: '2026-12-01T00:00:00Z',
      hasAttachment: true,
      htmlBody: [],
      textBody: [],
      bodyValues: {},
      attachments: [],
    },
  ],
}

const fetchApi = vi.fn(async (rawUrl: string) => {
  const url = String(rawUrl ?? '')
  if (url.includes('/folders')) return { folders: [] }
  if (url.includes('/threads/t1')) return thread
  if (url.includes('/threads')) return { threads: [], total: 0 }
  return {}
})

vi.mock('@/composables/useApi', () => ({
  useApi: () => ({ fetchApi }),
}))

vi.mock('@/composables/useFreshTotp', () => ({
  useFreshTotp: () => ({ ensureFreshTotp: vi.fn().mockResolvedValue(true), totpAwareFetch: vi.fn() }),
}))

const board = {
  address: 'kasserar@example.invalid',
  role: 'treasurer',
  display_name: 'Kasserar',
  unread: 0,
  total: 1,
  can_send_as: true,
  read_only: false,
}
const dmarc = {
  address: 'dmarc-reports@example.invalid',
  role: 'admin',
  display_name: 'DMARC reports',
  unread: 1,
  total: 1,
  can_send_as: false,
  read_only: true,
}

async function mountAt(address: string, mailboxes = [board, dmarc]) {
  const wrapper = mountWithPlugins(InboxView, {
    initialRoute: `/admin?address=${address}&thread=t1`,
    piniaOptions: {
      initialState: { inboxUnread: { mailboxes, accessible: true } },
    },
    global: { stubs: { ComposeModal: true, RichEditor: true, BroadcastHistory: true } },
  })
  await flushPromises()
  await flushPromises()
  return wrapper
}

function headerButtons(wrapper: Awaited<ReturnType<typeof mountAt>>) {
  return wrapper.findAll('article header button').map((b) => b.text())
}

describe('InboxView read-only mailbox (BRY-713)', () => {
  beforeEach(() => fetchApi.mockClear())

  it('hides reply and archive for dmarc-reports@', async () => {
    const wrapper = await mountAt(dmarc.address)
    const texts = headerButtons(wrapper)
    expect(texts.length).toBeGreaterThan(0)
    expect(texts.some((t) => t.includes('admin.inbox.reply.button'))).toBe(false)
    expect(texts.some((t) => t.includes('admin.inbox.archive'))).toBe(false)
    // Mark read stays: it is the one change a read-only mailbox allows.
    expect(texts.some((t) => t.includes('admin.inbox.markAs'))).toBe(true)
  })

  it('keeps reply and archive for a board mailbox', async () => {
    const wrapper = await mountAt(board.address)
    const texts = headerButtons(wrapper)
    expect(texts.some((t) => t.includes('admin.inbox.reply.button'))).toBe(true)
    expect(texts.some((t) => t.includes('admin.inbox.archive'))).toBe(true)
  })

  it('hides compose when no listed mailbox can send', async () => {
    const wrapper = await mountAt(dmarc.address, [dmarc])
    expect(wrapper.text()).not.toContain('Ny melding')
  })

  it('shows compose when a board mailbox can send', async () => {
    const wrapper = await mountAt(dmarc.address)
    expect(wrapper.text()).toContain('Ny melding')
  })
})
