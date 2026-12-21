import { describe, expect, it, vi } from 'vitest'
import type { ApiClient } from '../api/client'
import type { Resolved } from '../api/types'
import { createStore, type State, type Target, tabId } from './store'
import { openUrl, parseHash, syncUrl, targetOf, toUrl, type UrlWindow } from './url'

type FixtureCase = { name: string; home: string; workspace: string; target: Resolved; url: string }

const files = import.meta.glob('../../../internal/address/testdata/addresses.json', {
  eager: true,
  import: 'default',
})
const fixtures = (Object.values(files)[0] ?? []) as FixtureCase[]

function stateOf(scope: State['scope'], t?: Target, line?: number): State {
  const s: State = {
    root: { path: '/r', kind: 'folder', version: 'dev' },
    home: '/h',
    scope,
    tabs: [],
    follow: true,
    sizes: {},
  }
  if (t) {
    s.tabs = [{ id: tabId(t), target: t, title: 'x', preview: false }]
    s.active = tabId(t)
  }
  if (line !== undefined) s.cursor = { line, col: 1 }
  return s
}

function resolved(view: Resolved['view'], extra: Record<string, unknown> = {}): Resolved {
  return { url: 'http://127.0.0.1:7691/', view, ...extra } as unknown as Resolved
}

describe('toUrl fixtures', () => {
  const cases = fixtures.filter((c) => c.target.view !== 'folder' && c.target.view !== 'workspaces')
  it('has fixture cases', () => {
    expect(cases.length).toBeGreaterThan(0)
  })
  it.each(cases.map((c) => [c.name, c] as const))('%s', (_name, c) => {
    const { target } = targetOf(c.target, c.workspace)
    const s: State = {
      root: { path: c.workspace, kind: 'folder', version: 'dev' },
      home: c.home,
      scope: 'folder',
      tabs: target ? [{ id: tabId(target), target, title: 'x', preview: false }] : [],
      follow: true,
      sizes: {},
    }
    if (target) s.active = tabId(target)
    const want = c.url.slice('http://127.0.0.1:7691'.length)
    expect(toUrl(s)).toBe(want)
  })
})

describe('targetOf', () => {
  it('maps a code view and drops the old side', () => {
    const { target } = targetOf(
      resolved('code', { worktree: 'arbor', file: 'a.go', line: 4, side: 'old' }),
      '/r',
    )
    expect(target).toEqual({ kind: 'code', worktree: 'arbor', path: 'a.go', line: 4 })
  })

  it('maps a blob view with ref and range', () => {
    const { target } = targetOf(
      resolved('blob', { worktree: 'arbor', rev: 'feature/x', file: 'a.go', line: 2, end_line: 5 }),
      '/r',
    )
    expect(target).toEqual({
      kind: 'code',
      worktree: 'arbor',
      path: 'a.go',
      ref: 'feature/x',
      line: 2,
      endLine: 5,
    })
  })

  it('maps diff with base checkout', () => {
    const { target } = targetOf(
      resolved('diff', {
        worktree: 'arbor',
        file: 'a.go',
        base: 'checkout',
        mode: 'commits',
        line: 3,
        side: 'old',
      }),
      '/r',
    )
    expect(target).toEqual({
      kind: 'diff',
      worktree: 'arbor',
      path: 'a.go',
      line: 3,
      side: 'old',
      diff: { base: 'checkout', mode: 'commits', layout: 'unified' },
    })
  })

  it('maps commit and compare', () => {
    const commit = targetOf(
      resolved('commit', { worktree: 'arbor', rev: 'abc', file: 'a.go', side: 'old' }),
      '/r',
    ).target
    expect(commit).toMatchObject({ kind: 'commit', ref: 'abc', path: 'a.go', side: 'old' })
    const compare = targetOf(
      resolved('compare', { worktree: 'arbor', rev: 'feature/x', base: 'main', file: 'web' }),
      '/r',
    ).target
    expect(compare).toMatchObject({ kind: 'compare', ref: 'feature/x', path: 'web' })
    expect(compare?.diff?.base).toBe('main')
  })

  it('maps changes to ChangesSpec', () => {
    const { target } = targetOf(
      resolved('changes', {
        folder: '.',
        base: 'checkout',
        parts: ['.wt/a'],
        group: 'part',
        file: '.wt/a/x.go',
      }),
      '/r',
    )
    expect(target).toEqual({
      kind: 'changes',
      worktree: '',
      path: '.',
      changes: { parts: ['.wt/a'], base: 'checkout', group: 'part', file: '.wt/a/x.go' },
    })
  })

  it('gives no target for folder and workspaces', () => {
    expect(targetOf(resolved('folder', { folder: 'notes' }), '/r').target).toBeUndefined()
    expect(targetOf(resolved('workspaces'), '/r').target).toBeUndefined()
  })

  it.each(['flow', 'map', 'scan', 'clean'] as const)('maps page %s', (view) => {
    const { target } = targetOf(resolved(view, { worktree: 'arbor' }), '/r')
    expect(target?.kind).toBe(view)
    expect(target?.worktree).toBe('arbor')
  })
})

describe('parseHash', () => {
  it.each([
    ['#L3', { line: 3 }],
    ['#L3-L9', { line: 3, endLine: 9 }],
    ['#O4', { line: 4, side: 'old' }],
    ['#O4-O6', { line: 4, endLine: 6, side: 'old' }],
    ['#x', {}],
    ['', {}],
  ])('%s', (hash, want) => {
    expect(parseHash(hash)).toEqual(want)
  })
})

describe('url state', () => {
  const cases: { name: string; scope: State['scope']; target: Target; line?: number }[] = [
    {
      name: 'code',
      scope: 'folder',
      target: { kind: 'code', worktree: 'arbor', path: 'cmd/arbor/main.go' },
      line: 12,
    },
    {
      name: 'ref',
      scope: 'branches',
      target: { kind: 'code', worktree: 'cli', path: 'a.go', ref: 'feat/x' },
    },
    {
      name: 'slash and space',
      scope: 'worktrees',
      target: { kind: 'code', worktree: '.wt/my task/repo', path: 'my dir/a b.txt' },
    },
    {
      name: 'diff split',
      scope: 'worktrees',
      target: {
        kind: 'diff',
        worktree: 'w',
        path: 'a.go',
        diff: { mode: 'uncommitted', layout: 'split', base: 'origin/main' },
      },
      line: 46,
    },
    {
      name: 'diff default',
      scope: 'folder',
      target: { kind: 'diff', worktree: 'w', path: 'a.go', diff: { mode: 'all', layout: 'unified' } },
    },
  ]

  it.each(cases)('writes path address: $name', ({ scope, target, line }) => {
    const url = toUrl(stateOf(scope, target, line))
    expect(url.startsWith('/r/')).toBe(true)
    expect(url).not.toContain('?kind=')
    if (scope !== 'folder') expect(url).toContain(`scope=${scope}`)
    if (target.diff?.layout === 'split') expect(url).toContain('layout=split')
    if (target.diff?.mode === 'uncommitted') expect(url).toContain('mode=uncommitted')
  })

  it('writes the same link shape as Go Link', () => {
    const t: Target = { kind: 'code', worktree: 'arbor', path: 'cmd/arbor/main.go' }
    expect(toUrl(stateOf('folder', t, 12))).toBe('/r/arbor/cmd/arbor/main.go#L12')
  })

  it('keeps unknown keys', () => {
    const url = toUrl(stateOf('folder'), '?map=abc&scope=worktrees&x=1')
    expect(url).toBe('/r?map=abc&x=1')
  })

  it('writes #O for a diff cursor on the old side', () => {
    const s = stateOf('folder', {
      kind: 'diff',
      worktree: 'w',
      path: 'a.go',
      diff: { mode: 'all', layout: 'split' },
    })
    s.cursor = { line: 7, col: 1, side: 'old' }
    expect(toUrl(s)).toBe('/r/w/-/diff/a.go?layout=split#O7')
  })

  it('writes #L for a code cursor on the old side', () => {
    const s = stateOf('folder', { kind: 'code', worktree: 'w', path: 'a.go' })
    s.cursor = { line: 4, col: 1, side: 'old' }
    expect(toUrl(s)).toBe('/r/w/a.go#L4')
  })
})

function fakeWindow(href: string, extraLocation: Record<string, unknown> = {}) {
  const listeners = new Map<string, (e: Event) => void>()
  const replace = vi.fn()
  const reload = vi.fn()
  const url = new URL(href)
  const frames: (() => void)[] = []
  const win = {
    location: {
      href,
      origin: url.origin,
      pathname: url.pathname,
      search: url.search,
      hash: url.hash,
      reload,
      ...extraLocation,
    },
    history: { state: null as unknown, replaceState: replace },
    addEventListener: (name: string, fn: (e: Event) => void) => {
      listeners.set(name, fn)
    },
    removeEventListener: (name: string) => {
      listeners.delete(name)
    },
    requestAnimationFrame: (fn: () => void) => {
      frames.push(fn)
      return frames.length
    },
    cancelAnimationFrame: () => undefined,
  }
  return {
    win: win as unknown as UrlWindow,
    replace,
    reload,
    frames,
    pop: (state: unknown = null) => listeners.get('popstate')?.({ state } as PopStateEvent),
  }
}

describe('syncUrl', () => {
  it('keeps the history state when it replaces the URL', () => {
    const f = fakeWindow('http://127.0.0.1:7691/')
    const store = createStore({
      storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
    })
    store.root.value = { path: '/r', kind: 'folder', version: 'dev' }
    store.open({ kind: 'code', worktree: 'w', path: 'a.go' })
    const api = { call: vi.fn() } as unknown as ApiClient
    const stop = syncUrl(store, api, f.win)
    for (const fn of f.frames.splice(0)) fn()
    stop()
    expect(f.replace).toHaveBeenLastCalledWith(null, '', '/r/w/a.go')
  })

  it('resolves on popstate and reloads when the workspace changes', async () => {
    const f = fakeWindow('http://127.0.0.1:7691/~/ws2/arbor/a.go')
    const store = createStore({
      storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
    })
    store.root.value = { path: '/ws1', kind: 'folder', version: 'dev' }
    const call = vi.fn(async () => ({
      workspace: '/ws2',
      worktree: 'arbor',
      view: 'code' as const,
      file: 'a.go',
      url: 'http://127.0.0.1:7691/~/ws2/arbor/a.go',
    }))
    const api = { call } as unknown as ApiClient
    const stop = syncUrl(store, api, f.win)
    f.pop(null)
    await new Promise((r) => setTimeout(r, 0))
    stop()
    expect(call).toHaveBeenCalledWith('resolve', { target: 'http://127.0.0.1:7691/~/ws2/arbor/a.go' })
    expect(f.reload).toHaveBeenCalled()
    expect(store.activeTab.value?.target.path).toBe('a.go')
  })

  it('does not resolve on a map step popstate', async () => {
    const f = fakeWindow('http://127.0.0.1:7691/~/ws/arbor/a.go')
    const store = createStore({
      storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
    })
    const call = vi.fn()
    const api = { call } as unknown as ApiClient
    const stop = syncUrl(store, api, f.win)
    f.pop({ arborPage: 'p', arborMap: 3 })
    await new Promise((r) => setTimeout(r, 0))
    stop()
    expect(call).not.toHaveBeenCalled()
    expect(f.reload).not.toHaveBeenCalled()
  })
})

describe('openUrl', () => {
  it('replaces the address with the canonical path', async () => {
    const f = fakeWindow('http://127.0.0.1:7691/~/ws/arbor/a.go:12')
    const store = createStore({
      storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
    })
    store.home.value = '/ws'
    const call = vi.fn(async () => ({
      workspace: '/ws',
      worktree: 'arbor',
      view: 'code' as const,
      file: 'a.go',
      line: 12,
      url: 'http://127.0.0.1:7691/~/ws/arbor/a.go#L12',
      redirect: '/~/ws/arbor/a.go#L12',
    }))
    const api = { call } as unknown as ApiClient
    const r = await openUrl(store, api, f.win)
    expect(r.view).toBe('code')
    expect(f.replace).toHaveBeenCalledWith(null, '', '/~/ws/arbor/a.go#L12')
    expect(store.activeTab.value?.target).toMatchObject({ kind: 'code', path: 'a.go', line: 12 })
  })
})
