import { describe, it, expect, vi } from 'vitest'
import type { RouteLocationNormalized } from 'vue-router'
import { scrollBehavior } from '@/router'

vi.unmock('vue-i18n')
vi.unmock('@tanstack/vue-query')

function loc(path: string, query: Record<string, string> = {}, hash = ''): RouteLocationNormalized {
  return { path, query, hash } as unknown as RouteLocationNormalized
}

describe('scrollBehavior', () => {
  it('opens a new path at the top', () => {
    expect(scrollBehavior(loc('/admin/power'), loc('/admin/invoices'), null)).toEqual({ top: 0 })
  })

  it('keeps the position when only the query changes', () => {
    const to = loc('/admin/power', { tab: 'billing' })
    expect(scrollBehavior(to, loc('/admin/power', { tab: 'usage' }), null)).toBe(false)
  })

  it('returns to the saved position on back and forward', () => {
    const saved = { left: 0, top: 840 }
    expect(scrollBehavior(loc('/admin/invoices'), loc('/admin/power'), saved)).toEqual(saved)
  })

  it('opens at the top when only a route param changes', () => {
    expect(scrollBehavior(loc('/admin/members/2'), loc('/admin/members/1'), null)).toEqual({ top: 0 })
  })

  it('scrolls to the hash', () => {
    expect(scrollBehavior(loc('/docs', {}, '#faktura'), loc('/'), null)).toEqual({ el: '#faktura' })
  })

  it('scrolls to the hash when only the hash changes on the same path', () => {
    expect(scrollBehavior(loc('/docs', {}, '#kid'), loc('/docs', {}, '#faktura'), null)).toEqual({ el: '#kid' })
  })

  it('keeps the position when the hash is removed on the same path', () => {
    expect(scrollBehavior(loc('/docs'), loc('/docs', {}, '#faktura'), null)).toBe(false)
  })
})
