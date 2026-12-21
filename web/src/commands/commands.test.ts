import { signal } from '@preact/signals'
import { describe, expect, it } from 'vitest'
import { OPS } from '../api/ops.gen'
import type { Finding } from '../codemap/types'
import { createStore } from '../state/store'
import { MapHistory } from '../views/codemap/history'
import type { Command, Services } from '../workbench/registry'
import { coreCommands, formatKeys, keyAllowed, keySpecs, matchKeys, rank, rankCommands } from './commands'
import { diffCommands, neighbor } from './diffCommands'
import { BACK_KEYS, FORWARD_KEYS, mapCommands } from './map'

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
  it('matches Alt and an arrow key', () => {
    expect(matchKeys(ev({ key: 'ArrowLeft', altKey: true }), 'Alt+ArrowLeft', true)).toBe(true)
    expect(matchKeys(ev({ key: 'ArrowLeft' }), 'Alt+ArrowLeft', true)).toBe(false)
  })
})

describe('formatKeys', () => {
  it('writes the keys of the platform', () => {
    expect(formatKeys('Mod+Alt+B', true)).toBe('⌘⌥B')
    expect(formatKeys('Mod+K', false)).toBe('Ctrl+K')
    expect(formatKeys('?', false)).toBe('?')
  })
  it('writes the arrow keys as arrows', () => {
    expect(formatKeys('Alt+ArrowLeft', true)).toBe('⌥←')
    expect(formatKeys('Alt+ArrowLeft', false)).toBe('Alt+←')
    expect(formatKeys('Alt+ArrowRight', false)).toBe('Alt+→')
  })
})

describe('keyAllowed', () => {
  const plain = {}
  const outside = { outsideEditor: true }
  it('keeps a command with outsideEditor out of a code editor', () => {
    expect(keyAllowed('Alt+ArrowLeft', outside, { editable: false, editor: true })).toBe(false)
    expect(keyAllowed('Alt+ArrowLeft', outside, { editable: false, editor: false })).toBe(true)
    expect(keyAllowed('Alt+]', plain, { editable: false, editor: true })).toBe(true)
  })
  it('runs only a key with Mod in an editable field', () => {
    expect(keyAllowed('c', plain, { editable: true, editor: false })).toBe(false)
    expect(keyAllowed('Mod+K', plain, { editable: true, editor: true })).toBe(true)
    expect(keyAllowed('Mod+K', outside, { editable: true, editor: true })).toBe(false)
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

describe('map history commands', () => {
  const history = new MapHistory<string>((a, b) => a === b)
  const list = mapCommands({ map: { history } } as unknown as Services)
  const store = createStore({
    storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage,
  })
  it('has map.back and map.forward on Alt+Left and Alt+Right', () => {
    const back = list.find((c) => c.id === 'map.back')
    const forward = list.find((c) => c.id === 'map.forward')
    expect(back?.keys).toBe(BACK_KEYS)
    expect(forward?.keys).toBe(FORWARD_KEYS)
    expect(BACK_KEYS).toBe('Alt+ArrowLeft')
    expect(FORWARD_KEYS).toBe('Alt+ArrowRight')
    expect(back?.outsideEditor && forward?.outsideEditor).toBe(true)
    expect(back?.op).toBeUndefined()
    expect(back?.when?.(store)).toBe(false)
    expect(forward?.when?.(store)).toBe(false)
    history.push('a')
    history.push('b')
    expect(back?.when?.(store)).toBe(true)
    history.back()
    expect(forward?.when?.(store)).toBe(true)
  })
})

describe('calls commands', () => {
  const history = new MapHistory<string>((a, b) => a === b)
  const list = mapCommands({ map: { history } } as unknown as Services)
  it('has the calls commands, and each op exists', () => {
    const ids = [
      'map.entries',
      'map.view.calls',
      'map.view.map',
      'map.changesOnly',
      'map.openAll',
      'map.closeAll',
    ]
    const got = list.filter((c) => ids.includes(c.id))
    expect(got.map((c) => c.id).sort()).toEqual([...ids].sort())
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of got) if (c.op) expect(names.has(c.op), c.id).toBe(true)
    expect(list.find((c) => c.id === 'map.entries')?.op).toBe('map outline')
    expect(list.find((c) => c.id === 'map.scope.entries')).toBeDefined()
  })
})

describe('scan commands', () => {
  const history = new MapHistory<string>((a, b) => a === b)
  const selectedRow = signal<{ row: { id: string } } | undefined>(undefined)
  const byRow = signal<ReadonlyMap<string, readonly Partial<Finding>[]>>(new Map())
  const accepted: string[][] = []
  const sv = {
    map: { history, selectedRow },
    scan: { byRow, accept: async (_w: string, ids: string[]) => void accepted.push(ids) },
    store: createStore({ storage: { getItem: () => null, setItem: () => undefined } as unknown as Storage }),
  } as unknown as Services
  const list = mapCommands(sv)
  const store = sv.store
  it('has the scan commands, and each op exists', () => {
    const ids = ['map.view.risks', 'map.scan', 'scan.accept', 'scan.reopen', 'scan.copy']
    const got = list.filter((c) => ids.includes(c.id))
    expect(got.map((c) => c.id).sort()).toEqual([...ids].sort())
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of got) expect(c.op && names.has(c.op), c.id).toBe(true)
    expect(list.find((c) => c.id === 'scan.accept')?.op).toBe('scan accept')
    expect(list.find((c) => c.id === 'scan.reopen')?.op).toBe('scan reopen')
  })
  it('turns off scan.accept with no selected finding', async () => {
    const accept = list.find((c) => c.id === 'scan.accept')
    const reopen = list.find((c) => c.id === 'scan.reopen')
    expect(accept?.when?.(store)).toBe(false)
    selectedRow.value = { row: { id: 'pkg#A' } }
    expect(accept?.when?.(store)).toBe(false)
    byRow.value = new Map([['pkg#A', [{ id: 'g', risk: 'gain' }]]])
    expect(accept?.when?.(store)).toBe(false)
    byRow.value = new Map([
      [
        'pkg#A',
        [
          { id: 'h', risk: 'high' },
          { id: 'g', risk: 'gain' },
        ],
      ],
    ])
    expect(accept?.when?.(store)).toBe(true)
    expect(reopen?.when?.(store)).toBe(false)
    store.open({ kind: 'code', worktree: 'w', path: 'a.go' })
    await accept?.run(store)
    expect(accepted).toEqual([['h']])
    byRow.value = new Map([['pkg#A', [{ id: 'h', risk: 'high', accepted: true }]]])
    expect(accept?.when?.(store)).toBe(false)
    expect(reopen?.when?.(store)).toBe(true)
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

describe('changes commands', () => {
  const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage
  it('opens a changes target for the root with no focused node', async () => {
    const store = createStore({ storage })
    const explorer = { focused: signal<string | undefined>(undefined), nodeOf: () => undefined }
    const list = coreCommands({ store, explorer } as unknown as Services)
    const cmd = list.find((c) => c.id === 'changes.open')
    expect(cmd?.op).toBe('changes')
    await cmd?.run(store)
    expect(store.activeTab.value?.target).toMatchObject({ kind: 'changes', worktree: '', path: '.' })
  })
})
