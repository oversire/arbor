import { computed, effect, type ReadonlySignal, type Signal, signal } from '@preact/signals'
import type { ApiError } from '../api/client'

export type Scope = 'folder' | 'worktrees' | 'branches'
export type Root = { path: string; kind: 'repo' | 'folder'; version: string }
export type DiffSpec = {
  base?: string
  mode: 'all' | 'commits' | 'uncommitted' | 'commit'
  commit?: string
  layout: 'unified' | 'split'
}
export type ChangesSpec = {
  parts: string[]
  base?: string
  group?: 'part' | 'repo'
  file?: string
}
export type Target = {
  kind: string
  worktree: string
  path: string
  ref?: string
  line?: number
  endLine?: number
  side?: 'old'
  diff?: DiffSpec
  changes?: ChangesSpec
}
export type TabId = string
export type Tab = { id: TabId; target: Target; title: string; preview: boolean }
export type Cursor = { line: number; col: number; side?: 'old' }
// What the code map shows: a worktree and, in follow mode, the file, the line and the symbol id of the cursor.
export type MapFocus = { worktree: string; path?: string; line?: number; symbol?: string; section?: string }
export type Sizes = Record<string, number>
export type Panels = { side: boolean; right: boolean; bottom: boolean }
export type State = {
  root: Root
  home: string
  scope: Scope
  tabs: Tab[]
  active?: TabId
  cursor?: Cursor
  follow: boolean
  pin?: MapFocus
  sizes: Sizes
}
export type Loadable<T> =
  | { state: 'idle' }
  | { state: 'loading' }
  | { state: 'ready'; value: T }
  | { state: 'error'; error: ApiError }

export const DEFAULT_DIFF: DiffSpec = { mode: 'all', layout: 'unified' }

const SIZES_KEY = 'arbor.sizes'
const PANELS_KEY = 'arbor.panels'
const DEFAULT_PANELS: Panels = { side: true, right: true, bottom: true }

export function tabId(t: Target): TabId {
  const base = `${t.kind}|${t.worktree}|${t.ref ?? ''}`
  if (t.kind === 'commit' || t.kind === 'compare') return base
  return `${base}|${t.path}`
}

// The titles of the page tabs: tabs with no file.
const PAGE_TITLES: Record<string, string> = {
  changes: 'Changes',
  clean: 'Clean up',
  commit: 'Commit',
  compare: 'Compare',
  flow: 'Flows',
  map: 'Calls',
  scan: 'Scan',
}

// A file tab shows a file. The other tabs are pages: clean up, flow map, code map, scan.
export function isFileTarget(t: Target | undefined): boolean {
  return t?.kind === 'code' || t?.kind === 'diff'
}

function baseName(path: string): string {
  return path.split('/').filter(Boolean).pop() ?? path
}

function load<T>(storage: Storage, key: string, ok: (v: unknown) => v is T, def: T): T {
  try {
    const raw = storage.getItem(key)
    if (raw === null) return def
    const v: unknown = JSON.parse(raw)
    return ok(v) ? v : def
  } catch {
    return def
  }
}

const isSizes = (v: unknown): v is Sizes =>
  typeof v === 'object' &&
  v !== null &&
  Object.values(v).every((n) => typeof n === 'number' && Number.isFinite(n))

const isPanels = (v: unknown): v is Panels =>
  typeof v === 'object' &&
  v !== null &&
  (['side', 'right', 'bottom'] as const).every((k) => typeof (v as Record<string, unknown>)[k] === 'boolean')

// The UI state. Each view reads the signals and calls the actions.
export class Store {
  readonly root = signal<Root | undefined>(undefined)
  readonly home = signal('')
  // A folder that the explorer reveals after a path address opens.
  readonly revealFolder = signal<{ worktree: string; path: string } | undefined>(undefined)
  readonly scope = signal<Scope>('folder')
  readonly tabs = signal<Tab[]>([])
  readonly active = signal<TabId | undefined>(undefined)
  readonly cursor = signal<Cursor | undefined>(undefined)
  readonly follow = signal(true)
  readonly pin = signal<MapFocus | undefined>(undefined)
  readonly sizes: Signal<Sizes>
  readonly panels: Signal<Panels>
  readonly sideView = signal('explorer')
  readonly rightView = signal<string | undefined>(undefined)
  readonly bottomView = signal<string | undefined>(undefined)
  readonly changedOnly = signal(false)
  // The symbol under the cursor: its name for the breadcrumb, and its id for the code map.
  readonly symbol = signal<string | undefined>(undefined)
  readonly symbolId = signal<string | undefined>(undefined)
  readonly message = signal('')
  readonly activeTab: ReadonlySignal<Tab | undefined>
  // The active tab when it is a file tab, else the last active file tab that is open. A page tab keeps the map focus.
  readonly fileTab: ReadonlySignal<Tab | undefined>
  readonly focus: ReadonlySignal<MapFocus | undefined>
  private readonly lastFile = signal<TabId | undefined>(undefined)
  private readonly stop: () => void
  private closeGuard: (id: TabId) => boolean = () => true

  constructor(deps: { storage: Storage }) {
    const { storage } = deps
    this.sizes = signal(load(storage, SIZES_KEY, isSizes, {}))
    this.panels = signal(load(storage, PANELS_KEY, isPanels, DEFAULT_PANELS))
    this.activeTab = computed(() => this.tabs.value.find((t) => t.id === this.active.value))
    this.fileTab = computed(() => {
      const tab = this.activeTab.value
      if (tab && isFileTarget(tab.target)) return tab
      return this.tabs.value.find((t) => t.id === this.lastFile.value)
    })
    this.focus = computed(() => (this.follow.value ? fromCursor(this) : this.pin.value))
    this.stop = effect(() => {
      const sizes = JSON.stringify(this.sizes.value)
      const panels = JSON.stringify(this.panels.value)
      try {
        storage.setItem(SIZES_KEY, sizes)
        storage.setItem(PANELS_KEY, panels)
      } catch {
        // Storage can be full or blocked. The UI works without it.
      }
    })
  }

  dispose(): void {
    this.stop()
  }

  open(t: Target, o: { preview?: boolean } = {}): void {
    const id = tabId(t)
    const preview = o.preview ?? false
    const tabs = this.tabs.peek()
    const have = tabs.find((x) => x.id === id)
    if (have) {
      this.reopen(tabs, have, t, preview)
      return
    }
    const title = PAGE_TITLES[t.kind] ?? baseName(t.path)
    const tab: Tab = { id, target: t, title, preview }
    const at = preview ? tabs.findIndex((x) => x.preview) : -1
    this.tabs.value = at >= 0 ? tabs.map((x, i) => (i === at ? tab : x)) : [...tabs, tab]
    this.activate(id)
  }

  private reopen(tabs: Tab[], have: Tab, t: Target, preview: boolean): void {
    const target = mergeTarget(have.target, t)
    if (target !== have.target || (have.preview && !preview)) {
      const previewNext = have.preview && preview
      this.tabs.value = tabs.map((x) => (x.id === have.id ? { ...x, target, preview: previewNext } : x))
    }
    this.activate(have.id)
  }

  // Sets a check that runs before a tab closes. It gives false to keep the tab.
  setCloseGuard(guard: (id: TabId) => boolean): void {
    this.closeGuard = guard
  }

  close(id: TabId): void {
    if (!this.closeGuard(id)) return
    const tabs = this.tabs.peek()
    const i = tabs.findIndex((x) => x.id === id)
    if (i < 0) return
    const rest = tabs.filter((x) => x.id !== id)
    this.tabs.value = rest
    if (this.active.peek() !== id) return
    const next = rest[i] ?? rest[i - 1]
    const file = this.fileTab.peek()?.id
    this.active.value = next?.id
    if (next && isFileTarget(next.target)) this.lastFile.value = next.id
    this.cursor.value = lineCursor(next)
    if (this.fileTab.peek()?.id !== file) this.clearSymbol()
  }

  // The symbol of the map focus. It stays while the file of the focus stays.
  private clearSymbol(): void {
    this.symbol.value = undefined
    this.symbolId.value = undefined
  }

  activate(id: TabId): void {
    const prev = this.active.peek()
    const cursor = this.cursor.peek()
    let tabs = this.tabs.peek()
    if (prev && prev !== id && cursor !== undefined) {
      tabs = tabs.map((x) => {
        if (x.id !== prev) return x
        const target: Target = { ...x.target, line: cursor.line }
        if (cursor.side === 'old') target.side = 'old'
        else delete target.side
        return { ...x, target }
      })
      this.tabs.value = tabs
    }
    const tab = tabs.find((x) => x.id === id)
    if (!tab) return
    if (isFileTarget(tab.target) && this.fileTab.peek()?.id !== id) this.clearSymbol()
    this.active.value = id
    if (isFileTarget(tab.target)) this.lastFile.value = id
    this.cursor.value = lineCursor(tab)
  }

  // Changes the target of one tab in place. The tab keeps its id and its place.
  retarget(id: TabId, patch: Partial<Target>): void {
    const tabs = this.tabs.peek()
    if (!tabs.some((t) => t.id === id)) return
    this.tabs.value = tabs.map((t) => (t.id === id ? { ...t, target: { ...t.target, ...patch } } : t))
  }

  // Changes the diff settings of the active diff tab. The tab keeps its id.
  setDiff(patch: Partial<DiffSpec>): void {
    const id = this.active.peek()
    this.tabs.value = this.tabs
      .peek()
      .map((t) =>
        t.id === id && t.target.kind === 'diff'
          ? { ...t, target: { ...t.target, diff: { ...DEFAULT_DIFF, ...t.target.diff, ...patch } } }
          : t,
      )
  }

  setCursor(c: Cursor): void {
    this.cursor.value = c
  }

  setScope(s: Scope): void {
    this.scope.value = s
  }

  setSize(id: string, px: number): void {
    this.sizes.value = { ...this.sizes.peek(), [id]: Math.round(px) }
  }

  toggle(place: keyof Panels): void {
    const p = this.panels.peek()
    this.panels.value = { ...p, [place]: !p[place] }
  }

  setFollow(on: boolean): void {
    this.follow.value = on
  }

  pinMap(f: MapFocus): void {
    this.pin.value = f
    this.follow.value = false
  }

  snapshot(): State {
    const s: State = {
      root: this.root.peek() ?? { path: '', kind: 'folder', version: '' },
      home: this.home.peek(),
      scope: this.scope.peek(),
      tabs: this.tabs.peek(),
      follow: this.follow.peek(),
      sizes: this.sizes.peek(),
    }
    const active = this.active.peek()
    const cursor = this.cursor.peek()
    const pin = this.pin.peek()
    if (active !== undefined) s.active = active
    if (cursor !== undefined) s.cursor = cursor
    if (pin !== undefined) s.pin = pin
    return s
  }
}

function mergeTarget(have: Target, t: Target): Target {
  if (t.kind === 'changes' && have.kind === 'changes') {
    const target: Target = { ...withLine(have, t.line), path: t.path }
    if (t.changes !== undefined) target.changes = t.changes
    if (t.side !== undefined) target.side = t.side
    return target
  }
  if (t.kind !== 'commit' && t.kind !== 'compare' && t.kind !== 'changes') {
    return withLine(have, t.line)
  }
  const next: Target = { ...withLine(have, t.line), path: t.path }
  if (t.side !== undefined) next.side = t.side
  else delete next.side
  if (t.changes !== undefined) next.changes = t.changes
  return next
}

function withLine(t: Target, line: number | undefined): Target {
  return line === undefined ? t : { ...t, line }
}

function lineCursor(tab: Tab | undefined): Cursor | undefined {
  if (tab?.target.line === undefined) return undefined
  const cursor: Cursor = { line: tab.target.line, col: 1 }
  if (tab.target.side === 'old') cursor.side = 'old'
  return cursor
}

export function createStore(deps: { storage: Storage }): Store {
  return new Store(deps)
}

export function fromCursor(s: Store): MapFocus | undefined {
  const tab = s.fileTab.value
  if (!tab) return undefined
  const focus: MapFocus = { worktree: tab.target.worktree, path: tab.target.path }
  const line = tab === s.activeTab.value ? (s.cursor.value?.line ?? tab.target.line) : tab.target.line
  if (line !== undefined) focus.line = line
  const symbol = s.symbolId.value
  if (symbol !== undefined) focus.symbol = symbol
  return focus
}
