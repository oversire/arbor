import { describe, expect, it } from 'vitest'
import { createStore } from '../../state/store'
import type { UrlWindow } from '../../state/url'
import { type HistoryChange, historyButton, MapHistory, type MapNav, syncBrowserHistory } from './history'

const list = () => new MapHistory<string>((a, b) => a === b)

describe('MapHistory', () => {
  it('adds steps and moves back and forward', () => {
    const h = list()
    for (const e of ['a', 'b', 'c']) h.push(e)
    expect(h.back()).toBe('b')
    expect(h.back()).toBe('a')
    expect(h.back()).toBeUndefined()
    expect(h.canBack.value).toBe(false)
    expect(h.canForward.value).toBe(true)
    expect(h.forward()).toBe('b')
  })

  it('drops the forward steps on a push', () => {
    const h = list()
    for (const e of ['a', 'b', 'c']) h.push(e)
    h.back()
    h.push('d')
    expect(h.forward()).toBeUndefined()
    expect(h.place.value).toEqual({ at: 3, size: 3 })
    expect(h.current()?.entry).toBe('d')
  })

  it('merges two equal states in sequence', () => {
    const h = list()
    expect(h.push('a')).toBe(true)
    expect(h.push('a')).toBe(false)
    expect(h.size).toBe(1)
  })

  it('keeps 50 steps', () => {
    const h = list()
    for (let i = 1; i <= 60; i++) h.push(`s${i}`)
    expect(h.size).toBe(50)
    let last: string | undefined
    for (let i = 0; i < 49; i++) last = h.back()
    expect(last).toBe('s11')
    expect(h.canBack.value).toBe(false)
  })

  it('moves to an id, and to the oldest for a dropped id', () => {
    const h = new MapHistory<string>((a, b) => a === b, 3)
    const ids: number[] = []
    h.listen((c) => {
      if (c.kind === 'push') ids.push(c.id)
    })
    for (const e of ['a', 'b', 'c', 'd']) h.push(e)
    expect(h.moveTo(ids[2] ?? 0)).toBe('c')
    expect(h.moveTo(ids[2] ?? 0)).toBeUndefined()
    expect(h.moveTo(ids[0] ?? 0)).toBe('b')
    expect(h.moveTo(999)).toBeUndefined()
    expect(h.current()?.entry).toBe('b')
  })

  it('tells the listener about a push, the first push and a move', () => {
    const h = list()
    const got: HistoryChange[] = []
    const stop = h.listen((c) => got.push(c))
    h.push('a')
    h.push('b')
    h.back()
    h.back()
    h.forward()
    stop()
    h.push('c')
    expect(got).toEqual([
      { kind: 'push', id: 1, first: true },
      { kind: 'push', id: 2, first: false },
      { kind: 'move', id: 1, by: -1 },
      { kind: 'move', id: 2, by: 1 },
    ])
  })
})

describe('historyButton', () => {
  it('maps button 3 to back and 4 to forward', () => {
    expect(historyButton({ button: 3 })).toBe('back')
    expect(historyButton({ button: 4 })).toBe('forward')
    for (const button of [0, 1, 2]) expect(historyButton({ button })).toBeUndefined()
  })
})

type Call = { fn: 'replace' | 'push' | 'go'; state?: unknown; by?: number }

// A window that records the history calls and sends popstate on demand.
function fakeWindow() {
  const calls: Call[] = []
  const pops = new Set<(e: Event) => void>()
  const win = {
    location: { search: '', pathname: '/', hash: '' },
    history: {
      state: null,
      replaceState: (state: unknown) => calls.push({ fn: 'replace', state }),
      pushState: (state: unknown) => calls.push({ fn: 'push', state }),
      go: (by: number) => calls.push({ fn: 'go', by }),
    },
    addEventListener: (_: string, fn: (e: Event) => void) => pops.add(fn),
    removeEventListener: (_: string, fn: (e: Event) => void) => pops.delete(fn),
  } as unknown as UrlWindow
  const pop = (state: unknown) => {
    for (const fn of pops) fn({ state } as PopStateEvent)
  }
  return { win, calls, pop, listeners: () => pops.size }
}

function navSetup() {
  const history = list()
  const map = { history, moveTo: (id: number) => void history.moveTo(id) } as unknown as MapNav
  const store = createStore({
    storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
  })
  const w = fakeWindow()
  const stop = syncBrowserHistory(map, store, w.win)
  return { history, ...w, stop }
}

describe('syncBrowserHistory', () => {
  it('replaces the first entry and pushes each next step', () => {
    const env = navSetup()
    env.history.push('a')
    env.history.push('b')
    expect(env.calls.map((c) => c.fn)).toEqual(['replace', 'push'])
    const [first, next] = env.calls.map((c) => c.state as { arborPage: string; arborMap: number })
    expect(first?.arborMap).toBe(1)
    expect(next?.arborMap).toBe(2)
    expect(next?.arborPage).toBe(first?.arborPage)
    env.stop()
    expect(env.listeners()).toBe(0)
  })

  it('moves the browser with go on an in-app back', () => {
    const env = navSetup()
    env.history.push('a')
    env.history.push('b')
    env.history.back()
    expect(env.calls.at(-1)).toEqual({ fn: 'go', by: -1 })
  })

  it('moves the map on popstate of this page only', () => {
    const env = navSetup()
    env.history.push('a')
    env.history.push('b')
    const page = (env.calls[0]?.state as { arborPage: string } | undefined)?.arborPage
    env.pop({ arborPage: 'other', arborMap: 1 })
    env.pop(null)
    expect(env.history.current()?.entry).toBe('b')
    env.pop({ arborPage: page, arborMap: 1 })
    expect(env.history.current()?.entry).toBe('a')
    expect(env.calls.some((c) => c.fn === 'go')).toBe(false)
  })
})
