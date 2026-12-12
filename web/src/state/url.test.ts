import { describe, expect, it } from 'vitest'
import { createStore, type State, type Target, tabId } from './store'
import { fromUrl, syncUrl, toUrl, type UrlWindow } from './url'

function stateOf(scope: State['scope'], t?: Target, line?: number): State {
  const s: State = {
    root: { path: '/r', kind: 'folder', version: 'dev' },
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

const cases: { name: string; scope: State['scope']; target: Target; line?: number }[] = [
  {
    name: 'code',
    scope: 'folder',
    target: { kind: 'code', worktree: 'arbor', path: 'cmd/arbor/main.go' },
    line: 12,
  },
  { name: 'ref', scope: 'branches', target: { kind: 'code', worktree: 'cli', path: 'a.go', ref: 'feat/x' } },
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

describe('url', () => {
  it.each(cases)('round trip: $name', ({ scope, target, line }) => {
    const url = toUrl(stateOf(scope, target, line))
    const [path = '', hash = ''] = url.split('#')
    const back = fromUrl(path.slice(path.indexOf('?')), hash ? `#${hash}` : '')
    expect(back.scope).toBe(scope)
    expect(back.target).toEqual(line === undefined ? target : { ...target, line })
  })

  it('writes the same link as arbor open', () => {
    const t: Target = { kind: 'code', worktree: 'arbor', path: 'cmd/arbor/main.go' }
    expect(toUrl(stateOf('folder', t, 12))).toBe(
      '/?scope=folder&wt=arbor&f=cmd%2Farbor%2Fmain.go&kind=code#L12',
    )
    expect(fromUrl('?wt=arbor&f=cmd%2Farbor%2Fmain.go&kind=code', '#L12')).toEqual({
      target: { kind: 'code', worktree: 'arbor', path: 'cmd/arbor/main.go', line: 12 },
    })
    expect(fromUrl('?wt=proj&f=my+file.txt&kind=diff', '').target).toMatchObject({
      path: 'my file.txt',
      kind: 'diff',
    })
  })

  it('gives no target without wt', () => {
    expect(fromUrl('?scope=branches&f=a.go', '')).toEqual({ scope: 'branches' })
  })

  it('ignores a bad scope and a bad hash', () => {
    expect(fromUrl('?scope=nope&wt=w&f=a', '#x').target?.line).toBeUndefined()
    expect(fromUrl('?scope=nope', '').scope).toBeUndefined()
  })

  it.each(['flow', 'map'])('opens the page tab %s again', (kind) => {
    const target: Target = { kind, worktree: '.', path: `${kind}-page` }
    const url = toUrl(stateOf('folder', target))
    expect(fromUrl(url.slice(url.indexOf('?')), '').target).toEqual(target)
  })

  it('opens a scan tab from the URL', () => {
    const target: Target = { kind: 'scan', worktree: '.wt/task/repo', path: 'scan' }
    const url = toUrl(stateOf('worktrees', target))
    expect(url).toContain('kind=scan')
    expect(fromUrl(url.slice(url.indexOf('?')), '').target).toEqual(target)
  })

  it('gives code for an unknown kind', () => {
    expect(fromUrl('?wt=w&f=a.go&kind=nope', '').target?.kind).toBe('code')
  })

  it('keeps unknown keys', () => {
    const url = toUrl(stateOf('folder'), '?map=abc&scope=worktrees&x=1')
    expect(url).toBe('/?scope=folder&map=abc&x=1')
  })
})

describe('syncUrl', () => {
  it('keeps the history state when it replaces the URL', () => {
    const states: unknown[] = []
    const frames: (() => void)[] = []
    const win = {
      location: { search: '', pathname: '/', hash: '' },
      history: {
        state: { arborMap: 3 },
        replaceState: (state: unknown) => states.push(state),
      },
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      requestAnimationFrame: (fn: () => void) => frames.push(fn),
      cancelAnimationFrame: () => undefined,
    } as unknown as UrlWindow
    const store = createStore({
      storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
    })
    store.open({ kind: 'code', worktree: 'w', path: 'a.go' })
    const stop = syncUrl(store, win)
    for (const f of frames.splice(0)) f()
    stop()
    expect(states).toEqual([{ arborMap: 3 }])
  })
})
