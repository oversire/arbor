import { describe, expect, it } from 'vitest'
import { createStore, isFileTarget, type Target, tabId } from './store'

function memory(init: Record<string, string> = {}): Storage {
  const data = new Map(Object.entries(init))
  return {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: (k) => data.get(k) ?? null,
    key: (i) => [...data.keys()][i] ?? null,
    removeItem: (k) => void data.delete(k),
    setItem: (k, v) => void data.set(k, v),
  }
}

const code = (path: string, worktree = '.', extra: Partial<Target> = {}): Target => ({
  kind: 'code',
  worktree,
  path,
  ...extra,
})

describe('Store tabs', () => {
  it('opens and activates a tab', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    expect(s.tabs.value.map((t) => t.title)).toEqual(['a.go'])
    expect(s.active.value).toBe(s.tabs.value[0]?.id)
  })

  it('makes no new tab for the same target', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.open(code('b.go'))
    s.open(code('a.go'))
    expect(s.tabs.value).toHaveLength(2)
    expect(s.activeTab.value?.title).toBe('a.go')
  })

  it('makes two tabs for the same path in two worktrees', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', 'one'))
    s.open(code('a.go', 'two'))
    expect(s.tabs.value).toHaveLength(2)
  })

  it('makes two tabs for the same path as code and as diff', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.open({ kind: 'diff', worktree: '.', path: 'a.go' })
    expect(s.tabs.value).toHaveLength(2)
  })

  it('replaces a preview tab with the next preview', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.open(code('b.go'), { preview: true })
    s.open(code('c.go'), { preview: true })
    expect(s.tabs.value.map((t) => t.title)).toEqual(['a.go', 'c.go'])
  })

  it('keeps a preview tab when it opens again as a full tab', () => {
    const s = createStore({ storage: memory() })
    s.open(code('b.go'), { preview: true })
    s.open(code('b.go'))
    s.open(code('c.go'), { preview: true })
    expect(s.tabs.value.map((t) => t.title)).toEqual(['b.go', 'c.go'])
  })

  it('activates the right neighbour on close, else the left one', () => {
    const s = createStore({ storage: memory() })
    for (const p of ['a', 'b', 'c']) s.open(code(p))
    const [a, b, c] = s.tabs.value
    s.activate(b?.id ?? '')
    s.close(b?.id ?? '')
    expect(s.active.value).toBe(c?.id)
    s.close(c?.id ?? '')
    expect(s.active.value).toBe(a?.id)
    s.close(a?.id ?? '')
    expect(s.active.value).toBeUndefined()
  })

  it('puts back the cursor of a tab on activate', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.setCursor({ line: 42, col: 3 })
    s.open(code('b.go'))
    expect(s.cursor.value).toBeUndefined()
    s.setCursor({ line: 7, col: 1 })
    s.activate(s.tabs.value[0]?.id ?? '')
    expect(s.cursor.value?.line).toBe(42)
  })

  it('uses the line of the target on open', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', '.', { line: 9 }))
    expect(s.cursor.value).toEqual({ line: 9, col: 1 })
  })
})

describe('Store focus', () => {
  it('follows the cursor when follow is on and gives the pin when it is off', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', 'w'))
    s.setCursor({ line: 5, col: 1 })
    expect(s.focus.value).toEqual({ worktree: 'w', path: 'a.go', line: 5 })
    s.pinMap({ worktree: 'x', symbol: 'Run' })
    expect(s.follow.value).toBe(false)
    expect(s.focus.value).toEqual({ worktree: 'x', symbol: 'Run' })
    s.setFollow(true)
    expect(s.focus.value?.worktree).toBe('w')
  })
})

describe('Store page tabs', () => {
  const flow: Target = { kind: 'flow', worktree: '.', path: 'flow-map' }
  const map: Target = { kind: 'map', worktree: '.', path: 'code-map' }

  it('opens one tab for each page, with its title', () => {
    const s = createStore({ storage: memory() })
    s.open(flow)
    s.open(map)
    s.open(flow)
    expect(s.tabs.value.map((t) => t.title)).toEqual(['Flows', 'Calls'])
  })

  it('keeps the file tab and the focus while a page tab is active', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', 'w'))
    s.setCursor({ line: 7, col: 1 })
    s.symbolId.value = 'p#Run'
    s.open(flow)
    expect(s.activeTab.value?.target.kind).toBe('flow')
    expect(s.fileTab.value?.target.path).toBe('a.go')
    expect(s.focus.value).toEqual({ worktree: 'w', path: 'a.go', line: 7, symbol: 'p#Run' })
    s.activate(s.tabs.value[0]?.id ?? '')
    expect(s.focus.value).toEqual({ worktree: 'w', path: 'a.go', line: 7, symbol: 'p#Run' })
  })

  it('clears the symbol when another file tab becomes active', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', 'w'))
    s.symbolId.value = 'p#Run'
    s.open(flow)
    s.open(code('b.go', 'w'))
    expect(s.symbolId.value).toBeUndefined()
    expect(s.fileTab.value?.target.path).toBe('b.go')
  })

  it('loses the file tab when the file closes while a page tab is active', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go', 'w'))
    s.open(flow)
    s.close(s.tabs.value[0]?.id ?? '')
    expect(s.activeTab.value?.target.kind).toBe('flow')
    expect(s.fileTab.value).toBeUndefined()
    expect(s.focus.value).toBeUndefined()
  })

  it('tells a file target from a page target', () => {
    expect(
      ['code', 'diff', 'clean', 'flow', 'map'].map((kind) => isFileTarget({ ...code('a'), kind })),
    ).toEqual([true, true, false, false, false])
    expect(isFileTarget(undefined)).toBe(false)
  })
})

describe('Store storage', () => {
  it('writes the sizes and the panels and reads them back', () => {
    const storage = memory()
    const a = createStore({ storage })
    a.setSize('side', 300)
    a.toggle('bottom')
    const b = createStore({ storage })
    expect(b.sizes.value).toEqual({ side: 300 })
    expect(b.panels.value).toEqual({ side: true, right: true, bottom: false })
  })

  it('gives the defaults for bad JSON', () => {
    const s = createStore({ storage: memory({ 'arbor.sizes': '{nope', 'arbor.panels': '{"side":1}' }) })
    expect(s.sizes.value).toEqual({})
    expect(s.panels.value).toEqual({ side: true, right: true, bottom: true })
  })

  it('gives the defaults for a size that is not a number', () => {
    const s = createStore({ storage: memory({ 'arbor.sizes': '{"side":"wide"}' }) })
    expect(s.sizes.value).toEqual({})
  })
})

describe('Store cursor side', () => {
  it('passes the cursor side to snapshot', () => {
    const s = createStore({ storage: memory() })
    s.setCursor({ line: 3, col: 2, side: 'old' })
    expect(s.snapshot().cursor).toEqual({ line: 3, col: 2, side: 'old' })
  })

  it('keeps the side on the target of the old tab on activate', () => {
    const s = createStore({ storage: memory() })
    s.open({ kind: 'diff', worktree: 'w', path: 'a.go', diff: { mode: 'all', layout: 'unified' } })
    s.setCursor({ line: 5, col: 1, side: 'old' })
    s.open(code('b.go'))
    const old = s.tabs.value[0]
    expect(old?.target.line).toBe(5)
    expect(old?.target.side).toBe('old')
  })

  it('gives a cursor with side old for a tab with side old', () => {
    const s = createStore({ storage: memory() })
    s.open({
      kind: 'diff',
      worktree: 'w',
      path: 'a.go',
      line: 4,
      side: 'old',
      diff: { mode: 'all', layout: 'split' },
    })
    expect(s.cursor.value).toEqual({ line: 4, col: 1, side: 'old' })
  })
})

describe('Store diff tabs', () => {
  it('opens the same path as code and as diff in two tabs', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.open({ ...code('a.go'), kind: 'diff' })
    expect(s.tabs.value).toHaveLength(2)
  })
  it('changes the diff settings of the active diff tab and keeps its id', () => {
    const s = createStore({ storage: memory() })
    s.open({ ...code('a.go'), kind: 'diff' })
    const id = s.active.value
    s.setDiff({ layout: 'split' })
    s.setDiff({ mode: 'uncommitted' })
    expect(s.active.value).toBe(id)
    expect(s.activeTab.value?.target.diff).toEqual({ mode: 'uncommitted', layout: 'split' })
  })
  it('ignores setDiff on a code tab', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.setDiff({ layout: 'split' })
    expect(s.activeTab.value?.target.diff).toBeUndefined()
  })
})

describe('Store path tab targets', () => {
  it('keeps the same tab id for a commit target with another path', () => {
    const a: Target = { kind: 'commit', worktree: 'w', path: 'a.go', ref: 'abc' }
    const b: Target = { ...a, path: 'dir/b.go' }
    expect(tabId(a)).toBe(tabId(b))
  })

  it('keeps one commit tab and takes the new path', () => {
    const s = createStore({ storage: memory() })
    s.open({ kind: 'commit', worktree: 'w', path: 'a.go', ref: 'abc' })
    s.open({ kind: 'commit', worktree: 'w', path: 'dir/b.go', ref: 'abc' })
    expect(s.tabs.value).toHaveLength(1)
    expect(s.activeTab.value?.target.path).toBe('dir/b.go')
  })

  it('retarget changes one tab and keeps its id and order', () => {
    const s = createStore({ storage: memory() })
    s.open(code('a.go'))
    s.open(code('b.go'))
    const ids = s.tabs.value.map((t) => t.id)
    s.retarget(ids[0] ?? '', { path: 'c.go', line: 3 })
    expect(s.tabs.value.map((t) => t.id)).toEqual(ids)
    expect(s.tabs.value[0]?.target.path).toBe('c.go')
    expect(s.tabs.value[0]?.target.line).toBe(3)
  })

  it('includes home in the snapshot', () => {
    const s = createStore({ storage: memory() })
    s.home.value = '/Users/me'
    expect(s.snapshot().home).toBe('/Users/me')
  })
})
