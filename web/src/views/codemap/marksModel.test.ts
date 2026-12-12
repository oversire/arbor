import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClient } from '../../api/client'
import type { ArborEvent } from '../../api/types'
import type { Show } from '../../codemap/types'
import { createStore } from '../../state/store'
import { MarksModel } from './marksModel'
import { MapModel } from './model'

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

const storage = (init: Record<string, string> = {}) => {
  const mem = new Map<string, string>(Object.entries(init))
  return {
    getItem: (k: string) => mem.get(k) ?? null,
    setItem: (k: string, v: string) => void mem.set(k, v),
  } as unknown as Storage
}

// A file with no flow gives no nodes and no edges.
function marksBody(q: URLSearchParams, fileNodes: boolean): unknown {
  if (!q.get('file')) return load('marks/sample.json')
  const body = load('marks/sample-file.json') as object
  return fileNodes ? body : { ...body, nodes: [], edges: [] }
}

function setup(marksStorage: Storage = storage(), o: { fileNodes?: boolean } = {}) {
  const calls: URL[] = []
  const sources: { emit(ev: ArborEvent): void }[] = []
  const impl: typeof fetch = async (input) => {
    const url = new URL(String(input), 'http://x')
    calls.push(url)
    const q = url.searchParams
    let body: unknown = {}
    if (url.pathname === '/v1/map') body = q.get('file') ? withFile : sections
    else if (url.pathname === '/v1/map/impact') body = load('impact/sample.json')
    else if (url.pathname === '/v1/map/outline') body = load('outline/symbol.json')
    else if (url.pathname === '/v1/map/marks') body = marksBody(q, o.fileNodes ?? true)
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
  const marks = new MarksModel(api, store, map, { storage: marksStorage })
  const stops = [map.start(), marks.start()]
  const marksCalls = () => calls.filter((u) => u.pathname === '/v1/map/marks')
  const flush = () => vi.advanceTimersByTimeAsync(300)
  const openFile = async () => {
    store.open({ kind: 'code', worktree: 'sample', path: FILE, line: 40 })
    await flush()
  }
  const stop = () => {
    for (const s of stops) s()
    store.dispose()
  }
  return { store, map, marks, marksCalls, flush, openFile, sources, stop }
}

let env: ReturnType<typeof setup>

beforeEach(() => {
  vi.useFakeTimers()
  env = setup()
})

afterEach(() => {
  env.stop()
  vi.useRealTimers()
})

describe('settings', () => {
  it('is on with the preset Cost by default', () => {
    expect(env.marks.on.value).toBe(true)
    expect(env.marks.preset.value).toBe('cost')
  })

  it('keeps a custom choice in the storage', () => {
    const st = storage()
    const e = setup(st)
    e.marks.toggleKind('conc')
    expect(e.marks.preset.value).toBe('custom')
    const saved = JSON.parse(st.getItem('arbor.mapMarks') ?? '{}')
    expect(saved.on).toBe(true)
    expect(saved.kinds).toContain('conc')
    e.marks.setOn(false)
    expect(e.marks.preset.value).toBe('off')
    const again = setup(st)
    expect(again.marks.preset.value).toBe('off')
    expect(again.marks.kinds.value.has('conc')).toBe(true)
    e.stop()
    again.stop()
  })

  it('gives the default for a bad stored value', () => {
    for (const raw of ['{', '{"on":1,"kinds":[]}', '{"on":true,"kinds":["nope"]}', 'null']) {
      const e = setup(storage({ 'arbor.mapMarks': raw }))
      expect(e.marks.preset.value).toBe('cost')
      e.stop()
    }
  })

  it('loads the cost preset of v0.1.2 as the new cost preset', () => {
    const old = JSON.stringify({ on: true, kinds: ['sql', 'file', 'in', 'out', 'exe', 'loop', 'wait'] })
    const e = setup(storage({ 'arbor.mapMarks': old }))
    expect(e.marks.preset.value).toBe('cost')
    expect(e.marks.kinds.value.has('join')).toBe(true)
    e.stop()
  })

  it('turns the marks on with a preset', () => {
    env.marks.setOn(false)
    env.marks.setPreset('io')
    expect(env.marks.on.value).toBe(true)
    expect(env.marks.preset.value).toBe('io')
  })
})

describe('loads', () => {
  it('asks nothing with the marks off at the root, and one level at a zoomed section', async () => {
    env.marks.setOn(false)
    await env.openFile()
    expect(env.marksCalls()).toHaveLength(0)
    env.map.zoomTo('Events')
    await env.flush()
    expect(env.marksCalls().map((u) => u.searchParams.get('section'))).toEqual(['Events'])
    expect(env.marks.level.value.state).toBe('ready')
    expect(env.marks.detail.value.state).toBe('idle')
    expect(env.marks.flow.value.state).toBe('ready')
  })

  it('loads the root level for the root files with the marks off', async () => {
    env.marks.setOn(false)
    await env.openFile()
    expect(env.marksCalls()).toHaveLength(0)
    env.map.showRootFiles()
    await env.flush()
    expect(env.marksCalls().map((u) => u.searchParams.get('section'))).toEqual(['.'])
    expect(env.marks.level.value.state).toBe('ready')
  })

  it('asks with the file in the file scope', async () => {
    env.map.setMapScope('file')
    await env.openFile()
    const files = env.marksCalls().filter((u) => u.searchParams.get('file'))
    expect(files.map((u) => u.searchParams.get('file'))).toEqual([FILE])
    const detail = env.marks.detail.value
    expect(detail.state === 'ready' && detail.value.focus.kind).toBe('file')
  })

  it('shows the flow of the zoom section when the file has no flow', async () => {
    env.stop()
    env = setup(storage(), { fileNodes: false })
    env.map.setMapScope('file')
    await env.openFile()
    const level = env.marks.level.value
    expect(env.marks.flowFromLevel.value).toBe(true)
    expect(env.marks.flow.value).toEqual(level)
  })

  it('shows the flow of the file when it has one', async () => {
    env.map.setMapScope('file')
    await env.openFile()
    expect(env.marks.flowFromLevel.value).toBe(false)
    const flow = env.marks.flow.value
    expect(flow.state === 'ready' && flow.value.focus.kind).toBe('file')
  })

  it('uses the level again for the change scope at the root', async () => {
    env.map.setMapScope('change')
    await env.openFile()
    expect(env.marksCalls()).toHaveLength(1)
    expect(env.marksCalls()[0]?.searchParams.get('section')).toBe('.')
    expect(env.marks.detail.value).toEqual(env.marks.level.value)
    expect(env.marks.changeOnly.value).toBe(true)
  })

  it('loads both again on map.indexed', async () => {
    await env.openFile()
    const before = env.marksCalls().length
    expect(before).toBe(2)
    env.sources[0]?.emit({ kind: 'map.indexed', worktree: 'sample', time: '' })
    await env.flush()
    expect(env.marksCalls()).toHaveLength(before + 2)
  })
})

describe('only and highlight', () => {
  it('turns on and off', () => {
    env.marks.toggleOnly('sql')
    expect(env.marks.only.value).toBe('sql')
    env.marks.toggleOnly('file')
    expect(env.marks.only.value).toBe('file')
    env.marks.toggleOnly('file')
    expect(env.marks.only.value).toBeUndefined()
    env.marks.toggleHighlight('sql:events@events')
    expect(env.marks.highlight.value).toBe('sql:events@events')
    env.marks.toggleHighlight('sql:events@events')
    expect(env.marks.highlight.value).toBeUndefined()
  })

  it('shows no count with the marks off', () => {
    const c = [{ kind: 'sql' as const, count: 1, new: 0, changed: 0, removed: 0, state: 'same' as const }]
    expect(env.marks.visible(c)).toHaveLength(1)
    env.marks.setOn(false)
    expect(env.marks.visible(c)).toHaveLength(0)
  })
})

describe('the entries scope', () => {
  it('asks the marks of the section for the entries scope', async () => {
    await env.openFile()
    const section = env.map.focusSection.value
    env.map.setMapScope('entries')
    await env.flush()
    const last = env.marksCalls().at(-1)
    expect(last?.searchParams.get('section')).toBe(section)
    expect(last?.searchParams.get('file')).toBeNull()
  })
})
