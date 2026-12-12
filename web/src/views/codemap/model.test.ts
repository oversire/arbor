import { signal } from '@preact/signals'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClient } from '../../api/client'
import type { ArborEvent } from '../../api/types'
import type { Outline, OutlineRow, Show } from '../../codemap/types'
import { createStore, type Loadable } from '../../state/store'
import { Fetcher, FLOW_TARGET, MapModel, type MapScope, resolveScope } from './model'

const load = (name: string) => {
  const files = import.meta.glob('../../../../codemap/testdata/fixtures/**/*.json', {
    eager: true,
    import: 'default',
  })
  const hit = Object.entries(files).find(([f]) => f.endsWith(name))
  if (!hit) throw new Error(`no fixture ${name}`)
  return structuredClone(hit[1])
}

const FILE = 'events/retention.go'
const withFile = load('show/sample-file.json') as Show
const sections = { ...withFile, symbols: undefined } as unknown as Show
const symbolOutline = load('outline/symbol.json') as Outline

const storage = () => {
  const mem = new Map<string, string>()
  return {
    getItem: (k: string) => mem.get(k) ?? null,
    setItem: (k: string, v: string) => void mem.set(k, v),
  } as unknown as Storage
}

type Env = ReturnType<typeof setup>

function setup() {
  const calls: URL[] = []
  const sources: { emit(ev: ArborEvent): void }[] = []
  const impl: typeof fetch = async (input) => {
    const url = new URL(String(input), 'http://x')
    calls.push(url)
    const q = url.searchParams
    let body: unknown = {}
    if (url.pathname === '/v1/map') body = q.get('file') ? withFile : sections
    else if (url.pathname === '/v1/map/impact') body = load('impact/sample.json')
    else if (url.pathname === '/v1/map/outline') {
      body =
        q.get('symbol') === 'events#Retention.walk'
          ? { ...symbolOutline, rows: [row('x', 0)] }
          : symbolOutline
    }
    return new Response(JSON.stringify(body), { status: 200 })
  }
  const api = new ApiClient({
    token: 't',
    fetch: impl,
    eventSource: () => {
      const es = { close() {}, onopen: null, onerror: null, onmessage: null } as unknown as EventSource & {
        onmessage: ((m: MessageEvent) => void) | null
      }
      sources.push({ emit: (ev) => es.onmessage?.({ data: JSON.stringify(ev) } as MessageEvent) })
      return es
    },
  })
  const store = createStore({ storage: storage() })
  const map = new MapModel(api, store, { worktree: () => undefined }, { storage: storage() })
  const stop = map.start()
  const outlineCalls = () => calls.filter((u) => u.pathname === '/v1/map/outline')
  const flush = () => vi.advanceTimersByTimeAsync(300)
  return { api, store, map, stop, calls, outlineCalls, flush, sources }
}

function row(id: string, depth: number, over: Partial<OutlineRow> = {}): OutlineRow {
  return {
    id,
    depth,
    name: id,
    kind: 'func',
    file: FILE,
    line: 1,
    section: 'S',
    test: false,
    test_count: 0,
    children: 0,
    outside: false,
    cycle: false,
    ...over,
  }
}

let env: Env

beforeEach(() => {
  vi.useFakeTimers()
  env = setup()
})

afterEach(() => {
  env.stop()
  env.store.dispose()
  vi.useRealTimers()
})

async function openFile(line: number): Promise<void> {
  env.store.open({ kind: 'code', worktree: 'sample', path: FILE, line })
  await env.flush()
}

describe('resolveScope', () => {
  const table: [MapScope, { symbol: boolean; file: boolean }, string][] = [
    ['auto', { symbol: true, file: true }, 'symbol'],
    ['auto', { symbol: false, file: true }, 'file'],
    ['auto', { symbol: false, file: false }, 'section'],
    ['symbol', { symbol: true, file: true }, 'symbol'],
    ['symbol', { symbol: false, file: true }, 'file'],
    ['symbol', { symbol: false, file: false }, 'section'],
    ['file', { symbol: true, file: true }, 'file'],
    ['file', { symbol: true, file: false }, 'section'],
    ['section', { symbol: true, file: true }, 'section'],
    ['change', { symbol: false, file: false }, 'change'],
  ]
  for (const [scope, focus, want] of table) {
    it(`${scope} with symbol=${focus.symbol} file=${focus.file} gives ${want}`, () => {
      expect(resolveScope(scope, focus)).toBe(want)
    })
  }
})

describe('the symbol at the cursor', () => {
  it('sets the symbol of the store from the cursor', async () => {
    await openFile(40)
    expect(env.map.cursorSymbol.value?.id).toBe('events#Retention.Run')
    expect(env.store.symbol.value).toBe('Retention.Run')
    expect(env.store.focus.value?.symbol).toBe('events#Retention.Run')
    env.store.setCursor({ line: 16, col: 1 })
    expect(env.store.symbol.value).toBe('Retention')
    env.store.setCursor({ line: 1, col: 1 })
    expect(env.store.symbol.value).toBeUndefined()
  })

  it('finds the section of the file from its symbols', async () => {
    await openFile(40)
    expect(env.map.focusSection.value).toBe('Events/Retention')
    expect(env.map.effectiveScope.value).toBe('symbol')
  })

  it('does not ask for a file that is not code', async () => {
    env.store.open({ kind: 'code', worktree: 'sample', path: FILE, ref: 'main' })
    await env.flush()
    expect(env.calls.filter((u) => u.searchParams.get('file'))).toHaveLength(0)
  })
})

describe('follow and pin', () => {
  it('keeps the focus as the pin, and clears it with a second toggle', async () => {
    await openFile(40)
    env.map.toggleFollow()
    expect(env.store.follow.value).toBe(false)
    expect(env.store.pin.value).toMatchObject({
      worktree: 'sample',
      path: FILE,
      symbol: 'events#Retention.Run',
      section: 'Events/Retention',
    })
    env.map.toggleFollow()
    expect(env.store.follow.value).toBe(true)
    expect(env.store.pin.value).toBeUndefined()
  })

  it('follows the cursor only with Follow on', async () => {
    await openFile(40)
    env.map.toggleFollow()
    env.store.setCursor({ line: 16, col: 1 })
    await env.flush()
    expect(env.store.focus.value?.symbol).toBe('events#Retention.Run')
    env.map.toggleFollow()
    expect(env.store.focus.value?.symbol).toBe('events#Retention')
  })

  it('pins a section and sets the scope section', async () => {
    await openFile(40)
    env.map.pinSection('Store')
    expect(env.store.follow.value).toBe(false)
    expect(env.store.pin.value).toEqual({ worktree: 'sample', section: 'Store' })
    expect(env.map.mapScope.value).toBe('section')
    expect(env.map.effectiveScope.value).toBe('section')
    expect(env.map.focusSection.value).toBe('Store')
  })

  it('keeps the scope in the storage', () => {
    const st = storage()
    const m = new MapModel(env.api, env.store, { worktree: () => undefined }, { storage: st })
    m.setMapScope('change')
    expect(
      new MapModel(env.api, env.store, { worktree: () => undefined }, { storage: st }).mapScope.value,
    ).toBe('change')
  })
})

describe('gotoRow', () => {
  it('opens the file in the pinned worktree', async () => {
    env.store.pinMap({ worktree: 'other', section: 'S' })
    env.map.gotoRow({ file: 'x/y.go', line: 7 })
    expect(env.store.activeTab.value?.target).toMatchObject({ worktree: 'other', path: 'x/y.go', line: 7 })
  })

  it('moves the focus to the symbol of the row with Follow on', async () => {
    await openFile(40)
    env.map.gotoRow({ file: FILE, line: 27 })
    await env.flush()
    expect(env.store.focus.value?.symbol).toBe('events#Retention.Loop')
  })
})

describe('requests', () => {
  it('asks for the outline of the symbol once, after the delay', async () => {
    env.store.open({ kind: 'code', worktree: 'sample', path: FILE, line: 40 })
    await vi.advanceTimersByTimeAsync(50)
    expect(env.outlineCalls()).toHaveLength(0)
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(1)
    expect(env.outlineCalls()[0]?.searchParams.get('symbol')).toBe('events#Retention.Run')
    expect(env.outlineCalls()[0]?.searchParams.get('depth')).toBe('2')
    expect(env.map.outline.value.state).toBe('ready')
  })

  it('makes no request for a cursor move inside one symbol', async () => {
    await openFile(40)
    env.store.setCursor({ line: 41, col: 3 })
    env.store.setCursor({ line: 44, col: 1 })
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(1)
  })

  it('makes one request for a move to another symbol', async () => {
    await openFile(40)
    env.store.setCursor({ line: 28, col: 1 })
    await vi.advanceTimersByTimeAsync(50)
    expect(env.outlineCalls()).toHaveLength(1)
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(2)
    expect(env.outlineCalls()[1]?.searchParams.get('symbol')).toBe('events#Retention.Loop')
  })

  it('stops the request before a quick second move', async () => {
    await openFile(40)
    env.store.setCursor({ line: 28, col: 1 })
    await vi.advanceTimersByTimeAsync(50)
    env.store.setCursor({ line: 48, col: 1 })
    await env.flush()
    expect(env.outlineCalls().map((u) => u.searchParams.get('symbol'))).toEqual([
      'events#Retention.Run',
      'events#Retention.walk',
    ])
  })

  it('asks for the impact in the scope change', async () => {
    await openFile(40)
    env.map.setMapScope('change')
    await env.flush()
    expect(env.calls.some((u) => u.pathname === '/v1/map/impact')).toBe(true)
    expect(env.map.impact.value.state).toBe('ready')
  })

  it('loads again on map.indexed of the worktree', async () => {
    await openFile(40)
    const before = env.outlineCalls().length
    env.sources[0]?.emit({ kind: 'map.indexed', worktree: 'other', time: '' })
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(before)
    env.sources[0]?.emit({ kind: 'map.indexed', worktree: 'sample', time: '' })
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(before + 1)
  })
})

describe('scan hints', () => {
  it('counts findings.changed and does not reload the outline', async () => {
    await openFile(40)
    const before = env.outlineCalls().length
    const loads = env.map.loads.value
    env.sources.at(-1)?.emit({ kind: 'findings.changed', worktree: 'other', time: '' })
    await env.flush()
    expect(env.map.findingsHint.value).toBe(0)
    env.sources.at(-1)?.emit({ kind: 'findings.changed', worktree: 'sample', time: '' })
    await env.flush()
    expect(env.map.findingsHint.value).toBe(1)
    expect(env.map.loads.value).toBe(loads)
    expect(env.outlineCalls()).toHaveLength(before)
  })

  it('watches the worktree of an open Scan tab', async () => {
    await openFile(40)
    env.store.open({ kind: 'scan', worktree: 'feature', path: 'scan' })
    await env.flush()
    env.sources.at(-1)?.emit({ kind: 'findings.changed', worktree: 'feature', time: '' })
    await env.flush()
    expect(env.map.findingsHint.value).toBe(1)
  })
})

describe('index state', () => {
  it('tells indexed, indexing and none', async () => {
    expect(env.map.indexState.value).toBe('none')
    env.store.open({ kind: 'code', worktree: 'sample', path: FILE, line: 40 })
    expect(env.map.indexState.value).toBe('indexing')
    await env.flush()
    expect(env.map.indexState.value).toBe('indexed')
  })
})

describe('expand rows', () => {
  it('loads the callees of a row one time', async () => {
    await openFile(40)
    const r = row('events#Retention.walk', 1, { children: 1 })
    await env.map.expandRow('a/b', r)
    expect(env.map.expanded.value.get('a/b')).toBe(true)
    expect(env.map.children.value.get('events#Retention.walk')?.map((x) => x.id)).toEqual(['x'])
    const asked = env.outlineCalls().length
    await env.map.expandRow('a/b', r)
    expect(env.outlineCalls()).toHaveLength(asked)
  })

  it('flips the open state', () => {
    env.map.toggleRow('k', true)
    expect(env.map.expanded.value.get('k')).toBe(false)
    env.map.toggleRow('k', false)
    expect(env.map.expanded.value.get('k')).toBe(true)
  })
})

describe('zoom', () => {
  it('zooms to a section, pins it and sets the scope section', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    expect(env.map.zoom.value).toBe('Events')
    expect(env.store.pin.value).toEqual({ worktree: 'sample', section: 'Events' })
    expect(env.map.mapScope.value).toBe('section')
  })

  it('pins a file of the zoom section with the scope file', async () => {
    await openFile(40)
    env.map.zoomTo('Events/Retention')
    env.map.pinFile(FILE)
    expect(env.store.focus.value).toMatchObject({
      worktree: 'sample',
      path: FILE,
      section: 'Events/Retention',
    })
    expect(env.map.mapScope.value).toBe('file')
    expect(env.map.effectiveScope.value).toBe('file')
  })

  it('gives the cell of the focus at each zoom', async () => {
    await openFile(40)
    expect(env.map.cellOf()).toBe('Events')
    env.map.zoom.value = 'Events'
    expect(env.map.cellOf()).toBe('Events/Retention')
    env.map.zoom.value = 'Events/Retention'
    expect(env.map.cellOf()).toBe(FILE)
    env.map.zoom.value = 'Store'
    expect(env.map.cellOf()).toBeUndefined()
  })

  it('goes back to the root when the worktree changes', async () => {
    await openFile(40)
    env.map.zoomTo('Store')
    env.store.pinMap({ worktree: 'other', section: 'S' })
    expect(env.map.zoom.value).toBe('.')
  })
})

describe('root files', () => {
  it('shows the root files and pins the root section', async () => {
    await openFile(40)
    const scope = env.map.mapScope.value
    env.map.showRootFiles()
    expect(env.map.rootFiles.value).toBe(true)
    expect(env.map.rootFile.value).toBeUndefined()
    expect(env.map.zoom.value).toBe('.')
    expect(env.store.pin.value).toEqual({ worktree: 'sample', section: '.' })
    expect(env.map.mapScope.value).toBe(scope)
  })

  it('opens a root file in the editor and keeps the map', async () => {
    await openFile(40)
    env.map.showRootFiles()
    env.map.openRootFile('CLAUDE.md')
    expect(env.store.activeTab.value?.target).toEqual({ kind: 'code', worktree: 'sample', path: 'CLAUDE.md' })
    expect(env.store.activeTab.value?.preview).toBe(true)
    expect(env.store.focus.value).toEqual({ worktree: 'sample', section: '.' })
    expect(env.map.rootFiles.value).toBe(true)
    expect(env.map.rootFile.value).toBe('CLAUDE.md')
  })

  it('closes the list on a zoom', async () => {
    await openFile(40)
    env.map.openRootFile('CLAUDE.md')
    env.map.zoomTo('Events')
    expect(env.map.rootFiles.value).toBe(false)
    expect(env.map.zoom.value).toBe('Events')
  })

  it('closes the root files list when the worktree changes', async () => {
    await openFile(40)
    env.map.openRootFile('CLAUDE.md')
    env.store.pinMap({ worktree: 'other', section: 'S' })
    expect(env.map.rootFiles.value).toBe(false)
    expect(env.map.rootFile.value).toBeUndefined()
    expect(env.map.zoom.value).toBe('.')
  })
})

describe('history', () => {
  it('records one step for zoomTo', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    expect(env.map.history.size).toBe(2)
    env.map.zoomTo('Events/Retention')
    expect(env.map.history.size).toBe(3)
    expect(env.map.history.place.value).toEqual({ at: 3, size: 3 })
  })

  it('restores the zoom, the pin and the selected row on back', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    env.map.zoomTo('Events/Retention')
    env.map.gotoRow({ file: FILE, line: 27 }, 'k')
    expect(env.map.selected.value).toBe('k')
    env.map.back()
    env.map.back()
    expect(env.map.zoom.value).toBe('Events')
    expect(env.store.pin.value).toEqual({ worktree: 'sample', section: 'Events' })
    expect(env.map.selected.value).toBeUndefined()
    env.map.forward()
    env.map.forward()
    expect(env.map.zoom.value).toBe('Events/Retention')
    expect(env.map.selected.value).toBe('k')
  })

  it('goes back to Follow at the first step', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    env.map.back()
    expect(env.store.follow.value).toBe(true)
    expect(env.store.pin.value).toBeUndefined()
    expect(env.map.zoom.value).toBe('.')
  })

  it('keeps a restored zoom across a worktree change', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    env.store.pinMap({ worktree: 'other', section: 'S' })
    env.map.zoomTo('Store')
    expect(env.store.pin.value).toEqual({ worktree: 'other', section: 'Store' })
    env.map.back()
    expect(env.store.focus.value?.worktree).toBe('sample')
    expect(env.store.pin.value).toEqual({ worktree: 'sample', section: 'Events' })
    expect(env.map.zoom.value).toBe('Events')
  })

  it('makes no step for a click on the same section', async () => {
    await openFile(40)
    env.map.zoomTo('Events')
    env.map.zoomTo('Events')
    expect(env.map.history.size).toBe(2)
  })

  it('makes no step for Follow', async () => {
    await openFile(40)
    env.map.toggleFollow()
    env.map.toggleFollow()
    expect(env.map.history.size).toBe(0)
  })
})

describe('page tabs', () => {
  it('opens the flow map tab', () => {
    env.map.openTab('flow')
    expect(env.store.activeTab.value?.target).toEqual(FLOW_TARGET)
    expect(env.store.activeTab.value?.title).toBe('Flows')
  })

  it('keeps the focus and makes no request while the flow tab is active', async () => {
    await openFile(40)
    const files = () => env.calls.filter((u) => u.searchParams.get('file')).length
    const before = { files: files(), outline: env.outlineCalls().length, focus: env.store.focus.value }
    env.map.openTab('flow')
    await env.flush()
    expect(files()).toBe(before.files)
    expect(env.outlineCalls()).toHaveLength(before.outline)
    expect(env.store.focus.value).toEqual(before.focus)
    expect(env.map.effectiveScope.value).toBe('symbol')
    env.store.activate(env.store.fileTab.value?.id ?? '')
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(before.outline)
  })

  it('names the scope of the map', async () => {
    await openFile(40)
    expect(env.map.scopeName()).toBe('retention.go')
    env.map.pinSection('Events/Retention')
    expect(env.map.scopeName()).toBe('Retention')
    env.map.pinSection('.')
    expect(env.map.scopeName()).toBe('sample')
    env.map.setMapScope('change')
    expect(env.map.scopeName()).toBe('Change')
  })
})

describe('Fetcher', () => {
  it('keeps the old data while the same key loads again', async () => {
    const f = new Fetcher()
    const target = signal<Loadable<number>>({ state: 'idle' })
    f.into(target, 'k', async () => 1)
    await vi.advanceTimersByTimeAsync(0)
    expect(target.value).toEqual({ state: 'ready', value: 1 })
    let done: (v: number) => void = () => {}
    f.into(target, 'k', () => new Promise<number>((r) => (done = r)))
    expect(target.value).toEqual({ state: 'ready', value: 1 })
    done(2)
    await vi.advanceTimersByTimeAsync(0)
    expect(target.value).toEqual({ state: 'ready', value: 2 })
    f.into(target, 'other', () => new Promise<number>(() => {}))
    expect(target.value.state).toBe('loading')
  })
})

describe('calls', () => {
  const last = () => env.outlineCalls().at(-1)?.searchParams

  it('asks the entry points of the root for the entries scope', async () => {
    await openFile(40)
    env.map.showAllEntries()
    await env.flush()
    const entries = env.outlineCalls().filter((u) => u.searchParams.get('entries') !== null)
    expect(entries.map((u) => u.searchParams.get('entries'))).toEqual(['.'])
    expect(env.map.mapScope.value).toBe('entries')
    expect(env.map.scopeName()).toBe('all entry points')
  })

  it('shows only one tree and goes back', async () => {
    await openFile(40)
    env.map.showTree('events#Sweep')
    await env.flush()
    expect(last()?.get('symbol')).toBe('events#Sweep')
    expect(env.map.history.place.value.at).toBe(2)
    expect(env.map.callsName()).toBe('Sweep')
    env.map.back()
    expect(env.map.tree.value).toBeUndefined()
  })

  it('moves the selection with no step and selects with a step', async () => {
    await openFile(40)
    env.map.selectRow('k1', true)
    const size = env.map.history.size
    env.map.selectRow('k2', false)
    expect(env.map.history.size).toBe(size)
    expect(env.map.selected.value).toBe('k2')
    env.map.selectRow('k3', true)
    expect(env.map.history.size).toBe(size + 1)
  })

  it('opens all with one call of depth 6, and closes all', async () => {
    await openFile(40)
    const before = env.outlineCalls().length
    env.map.openAll()
    await env.flush()
    expect(env.outlineCalls()).toHaveLength(before + 1)
    expect(last()?.get('depth')).toBe('6')
    expect(env.map.openLevels.value).toBe(6)
    env.map.closeAll()
    await env.flush()
    expect(last()?.get('depth')).toBe('2')
    expect(env.map.openLevels.value).toBe(0)
  })

  it('filters the calls with changes only', async () => {
    await openFile(40)
    env.map.outline.value = {
      state: 'ready',
      value: {
        schema: 2,
        focus: { kind: 'section', id: '.' },
        title: 'All entry points',
        rows: [row('a', 0, { change: { kind: 'added', added: 2, removed: 0 } }), row('b', 0)],
      },
    }
    expect(env.map.calls.value.map((t) => t.key)).toEqual(['a', 'b'])
    env.map.setChangesOnly(true)
    expect(env.map.calls.value.map((t) => t.key)).toEqual(['a'])
  })

  it('loads reached-from one time for each selected symbol', async () => {
    await openFile(40)
    const [first, second] = env.map.calls.value
    expect(first && second).toBeTruthy()
    const reach = () => env.outlineCalls().filter((u) => u.searchParams.get('depth') === '1')
    env.map.selectRow(first?.key ?? '', false)
    await env.flush()
    expect(reach()).toHaveLength(1)
    expect(env.map.reachedFrom.value.state).toBe('ready')
    env.map.selectRow(second?.key ?? '', false)
    await env.flush()
    env.map.selectRow(first?.key ?? '', false)
    await env.flush()
    expect(reach()).toHaveLength(2)
    expect(reach().map((u) => u.searchParams.get('symbol'))).toEqual([first?.row.id, second?.row.id])
  })

  it('keeps the entries scope on a zoom', async () => {
    await openFile(40)
    env.map.showAllEntries()
    env.map.zoomTo('Events')
    expect(env.map.mapScope.value).toBe('entries')
    expect(env.store.focus.value?.section).toBe('Events')
  })

  it('reveals a path and loads the missing children', async () => {
    await openFile(40)
    await env.map.revealPath(['a', 'b', 'c', 'd'])
    expect(env.map.tree.value).toBe('a')
    expect([...env.map.expanded.value.entries()]).toEqual(
      expect.arrayContaining([
        ['a', true],
        ['a/b', true],
        ['a/b/c', true],
      ]),
    )
    expect(env.map.selected.value).toBe('a/b/c/d')
    expect(env.outlineCalls().filter((u) => u.searchParams.get('symbol') === 'c')).toHaveLength(1)
  })

  it('keeps a saved risks view', () => {
    const st = storage()
    st.setItem('arbor.mapView', 'risks')
    const m = new MapModel(env.api, env.store, { worktree: () => undefined }, { storage: st })
    expect(m.view.value).toBe('risks')
    st.setItem('arbor.mapView', 'odd')
    expect(new MapModel(env.api, env.store, { worktree: () => undefined }, { storage: st }).view.value).toBe(
      'calls',
    )
    m.setView('map')
    expect(new MapModel(env.api, env.store, { worktree: () => undefined }, { storage: st }).view.value).toBe(
      'map',
    )
  })
})
