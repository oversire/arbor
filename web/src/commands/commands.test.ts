import { describe, expect, it } from 'vitest'
import { OPS } from '../api/ops.gen'
import { createStore } from '../state/store'
import type { Command, Services } from '../workbench/registry'
import { coreCommands, formatKeys, keySpecs, matchKeys, rank, rankCommands } from './commands'
import { diffCommands, neighbor } from './diffCommands'

const ev = (
  o: Partial<Record<'key' | 'code' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey', string | boolean>>,
) =>
  ({
    key: '',
    code: '',
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...o,
  }) as Parameters<typeof matchKeys>[0]

describe('matchKeys', () => {
  it('matches Mod+K with Meta on a Mac', () => {
    expect(matchKeys(ev({ key: 'k', metaKey: true }), 'Mod+K', true)).toBe(true)
    expect(matchKeys(ev({ key: 'k', ctrlKey: true }), 'Mod+K', true)).toBe(false)
  })
  it('matches Mod+K with Ctrl on Linux', () => {
    expect(matchKeys(ev({ key: 'k', ctrlKey: true }), 'Mod+K', false)).toBe(true)
    expect(matchKeys(ev({ key: 'k', metaKey: true }), 'Mod+K', false)).toBe(false)
  })
  it('needs the exact modifiers', () => {
    expect(matchKeys(ev({ key: 'k' }), 'Mod+K', false)).toBe(false)
    expect(matchKeys(ev({ key: 'b', ctrlKey: true, altKey: true }), 'Mod+B', false)).toBe(false)
    expect(matchKeys(ev({ key: 'b', ctrlKey: true, altKey: true }), 'Mod+Alt+B', false)).toBe(true)
    expect(matchKeys(ev({ key: 'K', shiftKey: true }), 'K', false)).toBe(false)
  })
  it('matches a punctuation key and the physical key with Alt', () => {
    expect(matchKeys(ev({ key: '?', shiftKey: true }), '?', true)).toBe(true)
    expect(matchKeys(ev({ key: '‘', code: 'BracketRight', altKey: true }), 'Alt+]', true)).toBe(true)
    expect(matchKeys(ev({ key: 'Σ', code: 'KeyW', altKey: true }), 'Alt+W', true)).toBe(true)
  })
})

describe('formatKeys', () => {
  it('writes the keys of the platform', () => {
    expect(formatKeys('Mod+Alt+B', true)).toBe('⌘⌥B')
    expect(formatKeys('Mod+K', false)).toBe('Ctrl+K')
    expect(formatKeys('?', false)).toBe('?')
  })
})

describe('rankCommands', () => {
  const cmd = (title: string): Command => ({ id: title, title, run: () => undefined })
  it('puts a prefix match, then a word match, then a substring match', () => {
    const list = [
      cmd('Close the tab'),
      cmd('Explorer: show the folder'),
      cmd('Show or hide the side bar'),
      cmd('Go to file'),
    ]
    expect(rankCommands('sh', list).map((c) => c.title)).toEqual([
      'Show or hide the side bar',
      'Explorer: show the folder',
    ])
    expect(rankCommands('tab', list).map((c) => c.title)).toEqual(['Close the tab'])
    expect(rankCommands('', list)).toHaveLength(4)
    expect(rankCommands('zzz', list)).toEqual([])
  })
  it('ranks a file with the base name first', () => {
    expect(rank('main', ['cmd/arbor/main.go', 'domain/x.go', 'main_test.go'], (s) => s)).toEqual([
      'main_test.go',
      'cmd/arbor/main.go',
      'domain/x.go',
    ])
  })
})

describe('coreCommands', () => {
  const sv = {} as Services
  const list = coreCommands(sv)
  it('names an op that exists', () => {
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of list) if (c.op) expect(names.has(c.op), c.id).toBe(true)
  })
  it('has unique ids and keys', () => {
    expect(new Set(list.map((c) => c.id)).size).toBe(list.length)
    const keys = list.flatMap((c) => (c.keys ? [c.keys] : []))
    expect(new Set(keys).size).toBe(keys.length)
  })
})

describe('note commands', () => {
  const store = createStore({
    storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
  })
  const list = coreCommands({ store } as unknown as Services).filter(
    (c) => c.id.startsWith('note.') || c.id === 'view.notes',
  )
  it('has the four commands, and each op exists', () => {
    expect(list.map((c) => c.id).sort()).toEqual([
      'note.add',
      'note.closeRound',
      'note.copyPrompt',
      'view.notes',
    ])
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of list) if (c.op) expect(names.has(c.op), c.id).toBe(true)
  })
  it('adds a note only when an editor is open', () => {
    const add = list.find((c) => c.id === 'note.add')
    expect(add?.when?.(store)).toBe(false)
    store.open({ kind: 'code', worktree: '.', path: 'a.go' })
    expect(add?.when?.(store)).toBe(true)
  })
  it('has two key specs for the note form', () => {
    const add = list.find((c) => c.id === 'note.add')
    expect(keySpecs(add?.keys ?? '')).toEqual(['c', 'Mod+Alt+N'])
    expect(formatKeys('c Mod+Alt+N', true)).toBe('C or ⌘⌥N')
  })
})

describe('diffCommands', () => {
  const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage
  const make = () => {
    const store = createStore({ storage })
    const sv = { store } as unknown as Services
    return { store, list: diffCommands(sv) }
  }
  it('flips the layout of the active diff tab', () => {
    const { store, list } = make()
    store.open({ kind: 'diff', worktree: '.', path: 'a.go' })
    const toggle = list.find((c) => c.id === 'diff.layout.toggle')
    void toggle?.run(store)
    expect(store.activeTab.value?.target.diff?.layout).toBe('split')
    void toggle?.run(store)
    expect(store.activeTab.value?.target.diff?.layout).toBe('unified')
  })
  it('opens the diff of a code tab and the code of a diff tab', () => {
    const { store, list } = make()
    store.open({ kind: 'code', worktree: '.', path: 'a.go' })
    void list.find((c) => c.id === 'diff.open')?.run(store)
    expect(store.activeTab.value?.target.kind).toBe('diff')
    void list.find((c) => c.id === 'code.open')?.run(store)
    expect(store.tabs.value).toHaveLength(2)
    expect(store.activeTab.value?.target.kind).toBe('code')
  })
  it('names an op that exists, with unique ids and keys', () => {
    const { list } = make()
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of list) if (c.op) expect(names.has(c.op), c.id).toBe(true)
    expect(new Set(list.map((c) => c.id)).size).toBe(list.length)
  })
})

describe('neighbor', () => {
  const files = [{ path: 'a' }, { path: 'b' }, { path: 'c' }]
  it('wraps at both ends', () => {
    expect(neighbor(files, 'b', 1)).toBe('c')
    expect(neighbor(files, 'c', 1)).toBe('a')
    expect(neighbor(files, 'a', -1)).toBe('c')
  })
  it('starts at an end for an unknown path', () => {
    expect(neighbor(files, 'x', 1)).toBe('a')
    expect(neighbor(files, 'x', -1)).toBe('c')
    expect(neighbor([], 'x', 1)).toBeUndefined()
  })
})
