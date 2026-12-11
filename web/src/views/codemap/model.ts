import { batch, computed, effect, type ReadonlySignal, type Signal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../../api/client'
import type { ArborEvent } from '../../api/types'
import { childOn, folderSection, ROOT_ID, topSection } from '../../codemap/sections'
import { displayName, symbolAt } from '../../codemap/symbols'
import type { CodeSymbol, Impact, Outline, OutlineRow, Show } from '../../codemap/types'
import type { Loadable, MapFocus, Store, Target } from '../../state/store'
import type { ExplorerModel } from '../explorerModel'
import { MapHistory } from './history'

export type MapScope = 'auto' | 'symbol' | 'file' | 'section' | 'change'
export type EffectiveScope = Exclude<MapScope, 'auto'>
export type IndexState = 'none' | 'indexing' | 'indexed' | 'folders' | 'error'

export const SCOPES: readonly MapScope[] = ['auto', 'symbol', 'file', 'section', 'change']

// The page tabs of the map. They have no file, so the worktree and the path are fixed names.
export const FLOW_TARGET: Target = { kind: 'flow', worktree: '.', path: 'flow-map' }
export const MAP_TARGET: Target = { kind: 'map', worktree: '.', path: 'code-map' }

const SCOPE_KEY = 'arbor.mapScope'
const DEBOUNCE_MS = 120
const OUTLINE_DEPTH = 2

// The mock rules: Auto picks the narrowest scope that the focus can show. A scope with no data falls back to a wider one.
export function resolveScope(scope: MapScope, focus: { symbol: boolean; file: boolean }): EffectiveScope {
  let s: EffectiveScope
  if (scope === 'auto') s = focus.symbol ? 'symbol' : focus.file ? 'file' : 'section'
  else s = scope
  if (s === 'symbol' && !focus.symbol) s = focus.file ? 'file' : 'section'
  if (s === 'file' && !focus.file) s = 'section'
  return s
}

// What the panel asks the server for. The key is the same for the same question.
type Request = { key: string; worktree: string; scope: EffectiveScope; id: string }

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

function isAbort(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError'
}

type Deps = { storage: Storage; delay?: number }

// One step of the map history: the state that a click changes.
export type MapEntry = {
  zoom: string
  follow: boolean
  pin?: MapFocus
  scope: MapScope
  rootFiles: boolean
  rootFile?: string
  row?: string
}

function samePin(a: MapFocus | undefined, b: MapFocus | undefined): boolean {
  if (a === undefined || b === undefined) return a === b
  return (
    a.worktree === b.worktree &&
    a.path === b.path &&
    a.line === b.line &&
    a.symbol === b.symbol &&
    a.section === b.section
  )
}

function sameEntry(a: MapEntry, b: MapEntry): boolean {
  return (
    a.zoom === b.zoom &&
    a.follow === b.follow &&
    samePin(a.pin, b.pin) &&
    a.scope === b.scope &&
    a.rootFiles === b.rootFiles &&
    a.rootFile === b.rootFile &&
    a.row === b.row
  )
}

// Runs loads into signals. The old data stays while the same question loads again.
export class Fetcher {
  private readonly seen = new Map<Signal<unknown>, string>()

  // Starts a load into target. It gives a function that stops the load.
  into<T>(
    target: Signal<Loadable<T>>,
    key: string,
    run: (o: { signal: AbortSignal }) => Promise<T>,
    delay = 0,
  ): () => void {
    const ac = new AbortController()
    const same = this.seen.get(target) === key && target.peek().state === 'ready'
    if (!same) target.value = { state: 'loading' }
    this.seen.set(target, key)
    const go = () =>
      run({ signal: ac.signal }).then(
        (value) => {
          if (!ac.signal.aborted) target.value = { state: 'ready', value }
        },
        (error: unknown) => {
          if (ac.signal.aborted || isAbort(error)) return
          target.value = {
            state: 'error',
            error: error instanceof ApiError ? error : new ApiError('internal', messageOf(error), 0),
          }
        },
      )
    const timer = delay > 0 ? setTimeout(() => void go(), delay) : undefined
    if (timer === undefined) void go()
    return () => {
      clearTimeout(timer)
      ac.abort()
    }
  }

  // Forgets the last question of target, so the next load does not keep its data.
  forget(target: Signal<unknown>): void {
    this.seen.delete(target)
  }
}

// The state of the code map panel. It follows the editor (Follow) or a pinned focus (Pinned).
export class MapModel {
  readonly mapScope: Signal<MapScope>
  readonly expanded = signal<ReadonlyMap<string, boolean>>(new Map())
  // The callees that were loaded for an expand, by row id.
  readonly children = signal<ReadonlyMap<string, readonly OutlineRow[]>>(new Map())
  // `map show --file` for the active tab.
  readonly fileSymbols = signal<Loadable<Show>>({ state: 'idle' })
  // The sections and the change counts of the worktree of the focus.
  readonly show = signal<Loadable<Show>>({ state: 'idle' })
  readonly outline = signal<Loadable<Outline>>({ state: 'idle' })
  readonly impact = signal<Loadable<Impact>>({ state: 'idle' })
  readonly cursorSymbol: ReadonlySignal<CodeSymbol | undefined>
  readonly focusWorktree: ReadonlySignal<string | undefined>
  readonly focusPath: ReadonlySignal<string | undefined>
  readonly focusSymbol: ReadonlySignal<string | undefined>
  // The section of the focus: the pinned one, or the section of the file.
  readonly focusSection: ReadonlySignal<string | undefined>
  readonly effectiveScope: ReadonlySignal<EffectiveScope>
  readonly indexState: ReadonlySignal<IndexState>
  // The section that the treemap shows. Only a click on a cell or on the crumb changes it.
  readonly zoom = signal(ROOT_ID)
  readonly history = new MapHistory<MapEntry>(sameEntry)
  // The body shows the list of the root files.
  readonly rootFiles = signal(false)
  // The root file that the list shows as open.
  readonly rootFile = signal<string | undefined>(undefined)
  // The key of the selected row.
  readonly selected = signal<string | undefined>(undefined)
  // Counts the change hints, so each load runs again.
  readonly loads: ReadonlySignal<number>
  private readonly fileWorktree: ReadonlySignal<string>
  private readonly filePath: ReadonlySignal<string>
  private readonly watched: ReadonlySignal<string>
  private readonly request: ReadonlySignal<Request | undefined>
  private readonly requestKey: ReadonlySignal<string>
  private readonly tick = signal(0)
  private readonly delay: number
  private readonly storage: Storage
  private readonly fetcher = new Fetcher()
  private readonly pending = new Set<string>()
  private reloadTimer: ReturnType<typeof setTimeout> | undefined
  // The worktree of the zoom. restore() sets it, so a restored zoom stays.
  private zoomWorktree: string | undefined

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
    private readonly explorer: Pick<ExplorerModel, 'worktree'>,
    deps: Deps,
  ) {
    this.delay = deps.delay ?? DEBOUNCE_MS
    this.storage = deps.storage
    this.loads = this.tick
    this.mapScope = signal(loadScope(deps.storage))
    const only = (t = store.fileTab.value) =>
      t && t.target.kind === 'code' && !t.target.ref && t.target.path ? t.target : undefined
    this.fileWorktree = computed(() => only()?.worktree ?? '')
    this.filePath = computed(() => only()?.path ?? '')
    this.cursorSymbol = computed(() => {
      const fs = this.fileSymbols.value
      const line = store.cursor.value?.line ?? store.fileTab.value?.target.line
      if (fs.state !== 'ready' || line === undefined) return undefined
      return symbolAt(
        (fs.value.symbols ?? []).filter((s) => s.file === this.filePath.value),
        line,
      )
    })
    this.focusWorktree = computed(() => store.focus.value?.worktree)
    this.focusPath = computed(() => store.focus.value?.path)
    this.focusSymbol = computed(() => store.focus.value?.symbol)
    this.focusSection = computed(() => this.sectionOf(store.focus.value))
    this.effectiveScope = computed(() =>
      resolveScope(this.mapScope.value, {
        symbol: this.focusSymbol.value !== undefined,
        file: this.focusPath.value !== undefined && this.focusSection.value !== undefined,
      }),
    )
    this.watched = computed(() =>
      [...new Set([this.fileWorktree.value, this.focusWorktree.value ?? ''])]
        .filter(Boolean)
        .sort()
        .join('\n'),
    )
    this.request = computed(() => this.requestOf())
    this.requestKey = computed(() => this.request.value?.key ?? '')
    this.indexState = computed(() => this.stateOf())
  }

  private sectionOf(f: MapFocus | undefined): string | undefined {
    if (!f) return undefined
    if (f.section !== undefined) return f.section
    if (f.path === undefined) return undefined
    const fs = this.fileSymbols.value
    if (fs.state === 'ready' && fs.value.worktree === f.worktree) {
      const own = fs.value.symbols?.find((s) => s.file === f.path)
      if (own) return own.section
    }
    const show = this.show.value
    if (show.state === 'ready' && show.value.worktree === f.worktree && show.value.lens === 'folder') {
      return folderSection(show.value.sections, f.path)
    }
    return undefined
  }

  private requestOf(): Request | undefined {
    const worktree = this.focusWorktree.value
    if (!worktree) return undefined
    const scope = this.effectiveScope.value
    const show = this.show.value
    if (show.state === 'ready' && show.value.indexers.length === 0) return undefined
    let id: string | undefined
    if (scope === 'symbol') id = this.focusSymbol.value
    else if (scope === 'file') id = this.focusPath.value
    else if (scope === 'section') id = this.focusSection.value
    else id = ''
    if (id === undefined) return undefined
    return { key: `${worktree}|${scope}|${id}`, worktree, scope, id }
  }

  private stateOf(): IndexState {
    if (this.focusWorktree.value === undefined) return 'none'
    const s = this.show.value
    if (s.state === 'error') return 'error'
    if (s.state !== 'ready') return 'indexing'
    return s.value.indexers.length > 0 ? 'indexed' : 'folders'
  }

  // Loads the data and loads it again when a hint comes. It gives a stop function.
  start(): () => void {
    this.zoomWorktree = this.focusWorktree.peek()
    const stops = [
      effect(() => {
        const now = this.focusWorktree.value
        if (now === this.zoomWorktree) return
        this.zoomWorktree = now
        batch(() => {
          this.zoom.value = ROOT_ID
          this.rootFiles.value = false
          this.rootFile.value = undefined
          this.selected.value = undefined
        })
      }),
      effect(() => {
        const s = this.cursorSymbol.value
        this.store.symbol.value = s ? displayName(s) : undefined
        this.store.symbolId.value = s?.id
      }),
      effect(() => this.loadFileSymbols()),
      effect(() => this.loadShow()),
      effect(() => this.loadFocus()),
      effect(() =>
        this.watched.value
          ? this.api.watch(this.watched.value.split('\n'), (ev) => this.onEvent(ev))
          : undefined,
      ),
      () => clearTimeout(this.reloadTimer),
    ]
    return () => {
      for (const stop of stops) stop()
    }
  }

  private loadFileSymbols(): (() => void) | undefined {
    const worktree = this.fileWorktree.value
    const file = this.filePath.value
    this.depend(this.tick)
    if (!worktree) {
      this.fileSymbols.value = { state: 'idle' }
      return undefined
    }
    return this.fetcher.into(this.fileSymbols, `file|${worktree}|${file}`, (opts) =>
      this.api.call('map show', { worktree, file }, opts),
    )
  }

  private loadShow(): (() => void) | undefined {
    const worktree = this.focusWorktree.value
    this.depend(this.tick)
    if (!worktree) {
      this.show.value = { state: 'idle' }
      return undefined
    }
    return this.fetcher.into(this.show, `show|${worktree}`, (opts) =>
      this.api.call('map show', { worktree }, opts),
    )
  }

  // Loads the outline or the impact of the focus. A new key waits for the delay, and a request that is not done stops.
  private loadFocus(): (() => void) | undefined {
    const key = this.requestKey.value
    this.depend(this.tick)
    const symbols = this.fileSymbols.value.state
    const req = this.request.peek()
    if (!req) {
      this.outline.value = { state: 'idle' }
      this.impact.value = { state: 'idle' }
      return undefined
    }
    // The cursor symbol is not known yet: wait, so the panel does not ask for the wrong scope first.
    if (symbols === 'loading' && this.store.follow.peek() && this.focusSymbol.peek() === undefined)
      return undefined
    const target = req.scope === 'change' ? this.impact : this.outline
    const other = req.scope === 'change' ? this.outline : this.impact
    other.value = { state: 'idle' }
    const stop = this.fetcher.into(
      target as Signal<Loadable<Outline | Impact>>,
      key,
      (opts) =>
        req.scope === 'change'
          ? this.api.call('map impact', { worktree: req.worktree }, opts)
          : this.api.call(
              'map outline',
              { worktree: req.worktree, [req.scope]: req.id, depth: OUTLINE_DEPTH },
              opts,
            ),
      this.delay,
    )
    return stop
  }

  // Subscribes the running effect to a signal.
  private depend(s: ReadonlySignal<unknown>): void {
    void s.value
  }

  private onEvent(ev: ArborEvent): void {
    const hit =
      ev.kind === 'resync' ||
      ((ev.kind === 'map.indexed' || ev.kind === 'worktree.changed') &&
        ev.worktree !== undefined &&
        this.watched.peek().split('\n').includes(ev.worktree))
    if (!hit) return
    clearTimeout(this.reloadTimer)
    this.reloadTimer = setTimeout(() => this.reload(), this.delay)
  }

  // Loads all data again.
  reload(): void {
    this.children.value = new Map()
    this.tick.value++
  }

  setMapScope(s: MapScope): void {
    this.mapScope.value = s
    try {
      this.storage.setItem(SCOPE_KEY, s)
    } catch {
      // Storage can be full or blocked. The scope stays in memory.
    }
  }

  // Follow becomes Pinned with the current focus and its section. Pinned becomes Follow.
  toggleFollow(): void {
    const { store } = this
    this.rootFiles.value = false
    this.rootFile.value = undefined
    if (!store.follow.peek()) {
      store.setFollow(true)
      store.pin.value = undefined
      return
    }
    const f = store.focus.peek()
    if (!f) {
      store.setFollow(false)
      return
    }
    const section = this.sectionOf(f)
    store.pinMap(section === undefined ? f : { ...f, section })
  }

  pinSection(id: string): void {
    this.navigate(() => this.pinSectionOnly(id))
  }

  private pinSectionOnly(id: string): void {
    const f = this.store.focus.peek()
    if (!f) return
    this.store.pinMap({ worktree: f.worktree, section: id })
    this.setMapScope('section')
    this.rootFiles.value = false
  }

  // Shows a section in the treemap and pins it.
  zoomTo(id: string): void {
    this.navigate(() => {
      this.zoom.value = id
      this.pinSectionOnly(id)
    })
  }

  // Pins a file of the zoom section and shows the file scope.
  pinFile(path: string): void {
    this.navigate(() => {
      const f = this.store.focus.peek()
      if (!f) return
      this.store.pinMap({ worktree: f.worktree, path, section: this.zoom.peek() })
      this.setMapScope('file')
      this.rootFiles.value = false
    })
  }

  // Shows the list of the root files. The scope stays.
  showRootFiles(): void {
    this.pinRootFiles(undefined)
  }

  // Opens a root file in the editor. The pin comes first, so the map stays on the list.
  openRootFile(path: string): void {
    const worktree = this.pinRootFiles(path)
    if (worktree === undefined) return
    this.store.open({ kind: 'code', worktree, path }, { preview: true })
  }

  private pinRootFiles(file: string | undefined): string | undefined {
    const worktree = this.store.focus.peek()?.worktree
    if (worktree === undefined) return undefined
    this.navigate(() => {
      this.store.pinMap({ worktree, section: ROOT_ID })
      this.zoom.value = ROOT_ID
      this.rootFiles.value = true
      this.rootFile.value = file
    })
    return worktree
  }

  back(): void {
    const e = this.history.back()
    if (e) this.restore(e)
  }

  forward(): void {
    const e = this.history.forward()
    if (e) this.restore(e)
  }

  // Moves to a step of the history, for the browser buttons.
  moveTo(id: number): void {
    const e = this.history.moveTo(id)
    if (e) this.restore(e)
  }

  private entry(): MapEntry {
    const { store } = this
    const e: MapEntry = {
      zoom: this.zoom.peek(),
      follow: store.follow.peek(),
      scope: this.mapScope.peek(),
      rootFiles: this.rootFiles.peek(),
    }
    const pin = store.follow.peek() ? undefined : store.pin.peek()
    if (pin !== undefined) e.pin = pin
    const file = this.rootFile.peek()
    if (file !== undefined) e.rootFile = file
    const row = this.selected.peek()
    if (row !== undefined) e.row = row
    return e
  }

  private restore(e: MapEntry): void {
    const { store } = this
    batch(() => {
      if (e.pin) store.pinMap(e.pin)
      else {
        store.setFollow(e.follow)
        store.pin.value = undefined
      }
      this.zoomWorktree = this.focusWorktree.peek()
      if (this.mapScope.peek() !== e.scope) this.setMapScope(e.scope)
      this.zoom.value = e.zoom
      this.rootFiles.value = e.rootFiles
      this.rootFile.value = e.rootFile
      this.selected.value = e.row
    })
  }

  // Records the state before and after one click as steps.
  private navigate(move: () => void): void {
    if (this.history.size === 0) this.history.push(this.entry())
    move()
    this.history.push(this.entry())
  }

  // Flips the open state of a row. wasOpen is the state that the user sees now.
  toggleRow(key: string, wasOpen: boolean): void {
    this.expanded.value = new Map(this.expanded.peek()).set(key, !wasOpen)
  }

  // Opens a row and loads its callees when they are not loaded.
  async expandRow(key: string, row: OutlineRow): Promise<void> {
    this.expanded.value = new Map(this.expanded.peek()).set(key, true)
    const worktree = this.store.focus.peek()?.worktree
    if (!worktree || this.children.peek().has(row.id) || this.pending.has(row.id)) return
    this.pending.add(row.id)
    try {
      const out = await this.api.call('map outline', { worktree, symbol: row.id, depth: OUTLINE_DEPTH })
      this.children.value = new Map(this.children.peek()).set(row.id, out.rows)
    } catch (err) {
      this.store.message.value = messageOf(err)
    } finally {
      this.pending.delete(row.id)
    }
  }

  // Opens the file of a row at its line, in the worktree of the focus. key selects the row.
  gotoRow(row: { file: string; line: number }, key?: string): void {
    const worktree = this.store.focus.peek()?.worktree
    if (!worktree) return
    this.navigate(() => {
      this.selected.value = key
    })
    this.store.open({ kind: 'code', worktree, path: row.file, line: row.line }, { preview: true })
  }

  // Shows the panel.
  reveal(): void {
    this.store.rightView.value = 'codemap'
    if (!this.store.panels.peek().right) this.store.toggle('right')
  }

  // Opens the flow map or the code map in an editor tab.
  openTab(kind: 'flow' | 'map'): void {
    this.store.open(kind === 'flow' ? FLOW_TARGET : MAP_TARGET)
  }

  // The name of what the map shows: the file, the section, the change, or the worktree at the root.
  scopeName(): string {
    const worktree = this.focusWorktree.value
    if (worktree === undefined) return 'no file'
    const scope = this.effectiveScope.value
    if (scope === 'change') return 'Change'
    const path = this.focusPath.value
    if ((scope === 'file' || scope === 'symbol') && path !== undefined)
      return path.split('/').filter(Boolean).pop() ?? path
    const section = this.focusSection.value
    if (section === undefined || section === ROOT_ID) return this.worktreeName(worktree)
    const show = this.show.value
    const own = show.state === 'ready' ? show.value.sections.find((s) => s.id === section) : undefined
    return own?.name ?? section
  }

  // The name of the zoom section: the worktree name at the root.
  zoomName(): string {
    const worktree = this.focusWorktree.value
    const zoom = this.zoom.value
    if (worktree === undefined) return 'no file'
    if (zoom === ROOT_ID) return this.worktreeName(worktree)
    const show = this.show.value
    const own = show.state === 'ready' ? show.value.sections.find((s) => s.id === zoom) : undefined
    return own?.name ?? zoom
  }

  // The cell of the treemap that holds the focus. In a zoomed section, an own file of the section is a cell.
  cellOf(): string | undefined {
    const show = this.show.value
    if (show.state !== 'ready') return undefined
    const zoom = this.zoom.value
    const section = this.focusSection.value
    if (zoom === ROOT_ID) return this.rootFiles.value ? ROOT_ID : topSection(show.value.sections, section)
    const path = this.focusPath.value
    if (section === zoom && path !== undefined) return path
    return childOn(show.value.sections, zoom, section)
  }

  worktreeName(id: string): string {
    return this.explorer.worktree(id)?.name ?? id
  }
}

function loadScope(storage: Storage): MapScope {
  try {
    const v = storage.getItem(SCOPE_KEY)
    return SCOPES.find((s) => s === v) ?? 'auto'
  } catch {
    return 'auto'
  }
}
