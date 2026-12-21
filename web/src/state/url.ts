import { effect } from '@preact/signals'
import type { ApiClient } from '../api/client'
import type { Resolved } from '../api/types'
import type { ChangesSpec, DiffSpec, Scope, State, Store, Target } from './store'

const KNOWN = ['scope', 'wt', 'f', 'ref', 'kind', 'base', 'mode', 'layout', 'part', 'group']
const PAGE_PATHS: Record<'map' | 'flow' | 'scan' | 'clean', string> = {
  map: 'code-map',
  flow: 'flow-map',
  scan: 'scan',
  clean: 'clean-plan',
}

function cleanPath(p: string): string {
  const parts = p.split('/').filter((s) => s && s !== '.')
  return `/${parts.join('/')}`
}

function joinPath(base: string, rel: string): string {
  if (!rel || rel === '.') return base
  if (rel.startsWith('/')) return rel
  return `${base.replace(/\/+$/, '')}/${rel}`
}

function escapeSegment(s: string): string {
  if (s === '-') return '%2D'
  let out = ''
  for (const ch of s) {
    if (/^[A-Za-z0-9\-_.~$&+=:@]$/.test(ch)) out += ch
    else out += encodeURIComponent(ch)
  }
  return out
}

function escapeSlash(p: string): string {
  return p
    .split('/')
    .filter((s) => s && s !== '.')
    .map(escapeSegment)
    .join('/')
}

export function addressPath(abs: string, home: string): string {
  const p = cleanPath(abs)
  let rel = p
  if (home) {
    const h = cleanPath(home)
    if (h !== '/' && (p === h || p.startsWith(`${h}/`))) {
      rel = p === h ? '/~' : `/~${p.slice(h.length)}`
    }
  }
  const parts = rel.split('/').filter(Boolean)
  if (parts.length === 0) return '/'
  return `/${parts.map(escapeSegment).join('/')}`
}

type QueryFields = { base: string; mode: string; parts: string[]; layout: string; group: string }

function filePart(file: string): string {
  return file ? `/${file}` : ''
}

function codePath(base: string, file: string, ref: string | undefined): string {
  if (ref) return `${base}/-/blob/${escapeSlash(ref)}${filePart(file)}`
  return `${base}${filePart(file)}`
}

function diffPath(base: string, file: string, diff: DiffSpec | undefined, f: QueryFields): string {
  f.base = diff?.base ?? ''
  f.mode = diff?.mode && diff.mode !== 'all' ? diff.mode : ''
  f.layout = diff?.layout === 'split' ? 'split' : ''
  return `${base}/-/diff${filePart(file)}`
}

function comparePath(base: string, file: string, t: Target, f: QueryFields): string {
  const spec = escapeSlash(`${t.diff?.base ?? ''}...${t.ref ?? ''}`)
  f.layout = t.diff?.layout === 'split' ? 'split' : ''
  return `${base}/-/compare/${spec}${filePart(file)}`
}

function changesPath(s: State, t: Target, f: QueryFields): string {
  const folder = addressPath(joinPath(s.root.path, t.path), s.home)
  const file = escapeSlash(t.changes?.file ?? '')
  f.base = t.changes?.base ?? ''
  f.parts.push(...(t.changes?.parts ?? []))
  f.group = t.changes?.group ?? ''
  return `${folder}/-/changes${filePart(file)}`
}

function viewPath(s: State, t: Target, f: QueryFields): string {
  if (t.kind === 'changes') return changesPath(s, t, f)
  const wtPath = t.worktree === '.' || t.worktree === '' ? s.root.path : joinPath(s.root.path, t.worktree)
  const base = addressPath(wtPath, s.home)
  const file = escapeSlash(t.path)
  switch (t.kind) {
    case 'diff':
      return diffPath(base, file, t.diff, f)
    case 'commit':
      return `${base}/-/commit/${escapeSlash(t.ref ?? '')}${filePart(file)}`
    case 'compare':
      return comparePath(base, file, t, f)
    case 'map':
    case 'flow':
    case 'scan':
    case 'clean':
      return `${base}/-/${t.kind}`
    default:
      return codePath(base, file, t.ref)
  }
}

function appendQuery(q: URLSearchParams, f: QueryFields, scope: Scope, keep: string): void {
  if (f.base) q.append('base', f.base)
  if (f.mode) q.append('mode', f.mode)
  for (const part of f.parts) q.append('part', part)
  if (f.layout) q.append('layout', f.layout)
  if (scope !== 'folder') q.append('scope', scope)
  if (f.group) q.append('group', f.group)
  for (const [k, v] of new URLSearchParams(keep)) {
    if (!KNOWN.includes(k)) q.append(k, v)
  }
}

function hashOf(s: State, t: Target | undefined): string {
  if (!t) return ''
  const cursor = s.cursor?.line
  const line = cursor ?? t.line
  if (line === undefined) return ''
  const side = s.cursor?.side ?? t.side
  const old = side === 'old' && (t.kind === 'diff' || t.kind === 'commit' || t.kind === 'compare')
  const prefix = old ? 'O' : 'L'
  let hash = `#${prefix}${line}`
  const end = cursor === undefined ? t.endLine : undefined
  if (end !== undefined && end > 0 && end !== line) hash += `-${prefix}${end}`
  return hash
}

// Makes the path address of the state. keep is the current query: its unknown keys stay.
export function toUrl(s: State, keep = ''): string {
  const tab = s.tabs.find((t) => t.id === s.active)
  const t = tab?.target
  const f: QueryFields = { base: '', mode: '', parts: [], layout: '', group: '' }
  const path = t ? viewPath(s, t, f) : addressPath(s.root.path, s.home)
  const q = new URLSearchParams()
  appendQuery(q, f, s.scope, keep)
  const query = q.toString()
  return `${path}${query ? `?${query}` : ''}${hashOf(s, t)}`
}

function worktreeOf(r: Resolved, root: string): string {
  const wt = r.worktree ?? ''
  if (!wt) return ''
  const cleanRoot = root.replace(/\/+$/, '')
  if (cleanRoot && wt === cleanRoot) return '.'
  if (cleanRoot && wt.startsWith(`${cleanRoot}/`)) return wt.slice(cleanRoot.length + 1)
  return wt
}

function modeOf(mode: string | undefined): DiffSpec['mode'] {
  if (mode === 'all' || mode === 'commits' || mode === 'uncommitted' || mode === 'commit') return mode
  return 'all'
}

function addLines(r: Resolved, t: Target): Target {
  if (r.line !== undefined) t.line = r.line
  if (r.end_line !== undefined) t.endLine = r.end_line
  return t
}

function addSide(r: Resolved, t: Target): Target {
  if (r.side === 'old') t.side = 'old'
  return t
}

function codeTarget(r: Resolved, worktree: string, path: string, blob: boolean): Target {
  const t: Target = { kind: 'code', worktree, path }
  if (blob && r.rev !== undefined) t.ref = r.rev
  return addLines(r, t)
}

function diffTarget(r: Resolved, worktree: string, path: string): Target {
  const diff: DiffSpec = { mode: modeOf(r.mode), layout: r.layout === 'split' ? 'split' : 'unified' }
  if (r.base !== undefined) diff.base = r.base
  return addSide(r, addLines(r, { kind: 'diff', worktree, path, diff }))
}

function commitTarget(r: Resolved, worktree: string, path: string): Target {
  const t: Target = { kind: 'commit', worktree, path }
  if (r.rev !== undefined) t.ref = r.rev
  return addSide(r, addLines(r, t))
}

function compareTarget(r: Resolved, worktree: string, path: string): Target {
  const diff: DiffSpec = { mode: 'all', layout: r.layout === 'split' ? 'split' : 'unified' }
  if (r.base !== undefined) diff.base = r.base
  const t: Target = { kind: 'compare', worktree, path, diff }
  if (r.rev !== undefined) t.ref = r.rev
  return addSide(r, addLines(r, t))
}

function changesTarget(r: Resolved): Target {
  const changes: ChangesSpec = { parts: r.parts ?? [] }
  if (r.base !== undefined) changes.base = r.base
  if (r.group !== undefined) changes.group = r.group
  if (r.file !== undefined) changes.file = r.file
  return { kind: 'changes', worktree: '', path: r.folder ?? '.', changes }
}

function pageTarget(view: 'map' | 'flow' | 'scan' | 'clean', worktree: string): Target {
  return { kind: view, worktree: worktree || '.', path: PAGE_PATHS[view] }
}

// Maps the output of resolve to a target.
export function targetOf(r: Resolved, root: string): { scope?: Scope; target?: Target } {
  const out: { scope?: Scope; target?: Target } = {}
  if (r.scope) out.scope = r.scope
  const worktree = worktreeOf(r, root)
  const path = r.file ?? ''
  switch (r.view) {
    case 'code':
      out.target = codeTarget(r, worktree, path, false)
      break
    case 'blob':
      out.target = codeTarget(r, worktree, path, true)
      break
    case 'diff':
      out.target = diffTarget(r, worktree, path)
      break
    case 'commit':
      out.target = commitTarget(r, worktree, path)
      break
    case 'compare':
      out.target = compareTarget(r, worktree, path)
      break
    case 'changes':
      out.target = changesTarget(r)
      break
    case 'map':
    case 'flow':
    case 'scan':
    case 'clean':
      out.target = pageTarget(r.view, worktree)
      break
    case 'folder':
    case 'workspaces':
      break
  }
  return out
}

// Reads the line hash: #L3, #L3-L9, #O4 or #O4-O6.
export function parseHash(hash: string): { line?: number; endLine?: number; side?: 'old' } {
  const m = /^#?([LO])(\d+)(?:-[LO](\d+))?$/.exec(hash)
  if (!m) return {}
  const out: { line?: number; endLine?: number; side?: 'old' } = {}
  const line = Number(m[2])
  if (line > 0) out.line = line
  if (m[3] !== undefined) {
    const end = Number(m[3])
    if (end > 0) out.endLine = end
  }
  if (m[1] === 'O') out.side = 'old'
  return out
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

// Resolves the address, opens the target and replaces the address with its canonical form.
export async function openUrl(store: Store, api: ApiClient, win: UrlWindow): Promise<Resolved> {
  const resolved = await api.call('resolve', { target: win.location.href })
  const extra: Resolved = { ...resolved }
  const search = new URL(win.location.href).searchParams
  const layout = search.get('layout')
  if (layout === 'split' || layout === 'unified') extra.layout = layout
  const scope = search.get('scope')
  if (scope === 'folder' || scope === 'worktrees' || scope === 'branches') extra.scope = scope
  const group = search.get('group')
  if (group === 'part' || group === 'repo') extra.group = group
  const root = resolved.workspace ?? store.root.peek()?.path ?? ''
  const { scope: scopeOut, target } = targetOf(extra, root)
  if (scopeOut) store.setScope(scopeOut)
  if (target) {
    store.open(target)
  } else if (resolved.view === 'folder') {
    store.revealFolder.value = {
      worktree: resolved.worktree ?? '',
      path: resolved.file ?? resolved.folder ?? '',
    }
  }
  const canonical = new URL(resolved.url, win.location.href)
  const want = canonical.pathname + canonical.search + canonical.hash
  const have = win.location.pathname + win.location.search + win.location.hash
  if (want !== have) win.history.replaceState(win.history.state, '', want)
  return resolved
}

// Writes the active tab and the cursor line to the address. popstate resolves the new address.
export function syncUrl(store: Store, api: ApiClient, win: UrlWindow): () => void {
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
    store.cursor.value?.side
    store.home.value
    if (!frame) frame = win.requestAnimationFrame(write)
  })
  const onPop = (e: Event) => {
    const state = (e as PopStateEvent).state as { arborMap?: unknown } | null
    if (state && typeof state.arborMap === 'number') return
    const prev = store.root.peek()?.path
    void openUrl(store, api, win)
      .then((r) => {
        if (r.workspace && prev && r.workspace !== prev) win.location.reload()
      })
      .catch((err: unknown) => {
        store.message.value = err instanceof Error ? err.message : String(err)
      })
  }
  win.addEventListener('popstate', onPop)
  return () => {
    stop()
    if (frame) win.cancelAnimationFrame(frame)
    win.removeEventListener('popstate', onPop)
  }
}
