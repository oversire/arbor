import { effect } from '@preact/signals'
import type { ChangesSpec, DiffSpec, Scope, State, Store, Target } from './store'

const SCOPES: readonly string[] = ['folder', 'worktrees', 'branches']
const MODES: readonly string[] = ['all', 'commits', 'uncommitted', 'commit']
const KNOWN = ['scope', 'wt', 'f', 'ref', 'kind', 'base', 'mode', 'layout', 'part', 'group', 'file']
const KINDS: readonly string[] = ['changes', 'diff', 'clean', 'flow', 'map', 'scan']

// Makes the link of the state. keep is the current query: its unknown keys stay.
function addTarget(q: URLSearchParams, t: Target): void {
  q.set('wt', t.worktree)
  q.set('f', t.path)
  if (t.ref) q.set('ref', t.ref)
  q.set('kind', t.kind)
  if (t.diff?.base) q.set('base', t.diff.base)
  if (t.diff) {
    q.set('mode', t.diff.mode)
    q.set('layout', t.diff.layout)
  }
  if (t.changes) addChanges(q, t.changes)
}

function addChanges(q: URLSearchParams, c: ChangesSpec): void {
  for (const part of c.parts) q.append('part', part)
  if (c.base) q.set('base', c.base)
  if (c.group) q.set('group', c.group)
  if (c.file) q.set('file', c.file)
}

export function toUrl(s: State, keep = ''): string {
  const q = new URLSearchParams()
  q.set('scope', s.scope)
  const tab = s.tabs.find((t) => t.id === s.active)
  const t = tab?.target
  if (t) addTarget(q, t)
  for (const [k, v] of new URLSearchParams(keep)) if (!KNOWN.includes(k)) q.append(k, v)
  const line = s.cursor?.line ?? t?.line
  return `/?${q.toString()}${t && line !== undefined ? `#L${line}` : ''}`
}

export function fromUrl(search: string, hash: string): Partial<State> & { target?: Target } {
  const q = new URLSearchParams(search)
  const out: Partial<State> & { target?: Target } = {}
  const scope = q.get('scope')
  if (scope && SCOPES.includes(scope)) out.scope = scope as Scope
  const wt = q.get('wt')
  if (wt === null) return out
  const target: Target = {
    kind: kindOf(q.get('kind')),
    worktree: wt,
    path: q.get('f') ?? '',
  }
  const ref = q.get('ref')
  if (ref) target.ref = ref
  const line = /^#L(\d+)$/.exec(hash)?.[1]
  if (line) target.line = Number(line)
  const diff = diffOf(q, target.kind)
  if (diff) target.diff = diff
  if (target.kind === 'changes') target.changes = changesOf(q)
  out.target = target
  return out
}

function kindOf(kind: string | null): string {
  return kind && KINDS.includes(kind) ? kind : 'code'
}

function changesOf(q: URLSearchParams): ChangesSpec {
  const changes: ChangesSpec = { parts: q.getAll('part') }
  const base = q.get('base')
  const group = q.get('group')
  const file = q.get('file')
  if (base) changes.base = base
  if (group === 'part' || group === 'repo') changes.group = group
  if (file) changes.file = file
  return changes
}

function diffOf(q: URLSearchParams, kind: string): DiffSpec | undefined {
  if (kind === 'changes') return undefined
  const mode = q.get('mode')
  const layout = q.get('layout')
  const base = q.get('base')
  if (kind !== 'diff' && !mode && !layout && !base) return undefined
  const diff: DiffSpec = {
    mode: mode && MODES.includes(mode) ? (mode as DiffSpec['mode']) : 'all',
    layout: layout === 'split' ? 'split' : 'unified',
  }
  if (base) diff.base = base
  return diff
}

export type UrlWindow = Pick<
  Window,
  | 'location'
  | 'history'
  | 'addEventListener'
  | 'removeEventListener'
  | 'requestAnimationFrame'
  | 'cancelAnimationFrame'
>

// Opens the scope and the target of the link.
export function applyUrl(store: Store, win: UrlWindow): void {
  const { scope, target } = fromUrl(win.location.search, win.location.hash)
  if (scope) store.setScope(scope)
  if (target?.path) store.open(target)
}

// Writes the active tab and the cursor line to the address. popstate opens the target.
export function syncUrl(store: Store, win: UrlWindow): () => void {
  let frame = 0
  const write = () => {
    frame = 0
    const url = toUrl(store.snapshot(), win.location.search)
    if (url !== win.location.pathname + win.location.search + win.location.hash) {
      win.history.replaceState(win.history.state, '', url)
    }
  }
  const stop = effect(() => {
    store.activeTab.value
    store.scope.value
    store.cursor.value?.line
    if (!frame) frame = win.requestAnimationFrame(write)
  })
  const onPop = () => applyUrl(store, win)
  win.addEventListener('popstate', onPop)
  return () => {
    stop()
    if (frame) win.cancelAnimationFrame(frame)
    win.removeEventListener('popstate', onPop)
  }
}
