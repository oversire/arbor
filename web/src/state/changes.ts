import { computed, effect, type ReadonlySignal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { OpInputs } from '../api/ops.gen'
import type { Changes, ChangesPart, ChangesRepo, FileDiff } from '../api/types'
import type { ExplorerModel } from '../views/explorerModel'
import type { ChangesSpec, Loadable, Store, Target } from './store'

export type Grouping = 'part' | 'repo'
export type StatusGroup = 'new' | 'changed' | 'deleted'

export type ChangeFile = {
  part: string
  repo: string
  repoName: string
  worktree: string
  file: FileDiff
  sub: string
  base: string
}

export type ChangesFilter = {
  repo?: string
  part?: string
  query: string
  hidden: ReadonlySet<StatusGroup>
  hideClean: boolean
}

export type ChangeRow = {
  id: string
  kind: 'part' | 'repo' | 'folder' | 'file'
  name: string
  depth: number
  files: number
  additions: number
  deletions: number
  open: boolean
  file?: ChangeFile
  error?: string
  note?: string
}

type FolderNode = {
  dirs: Map<string, FolderNode>
  files: { name: string; file: ChangeFile }[]
  filesCount: number
  additions: number
  deletions: number
}

const DEFAULT_FILTER: ChangesFilter = { query: '', hidden: new Set<StatusGroup>(), hideClean: true }
const MIN_LOAD_MS = 500

function stripSlash(p: string): string {
  return p.length > 1 && p.endsWith('/') ? p.replace(/\/+$/, '') : p
}

function relBelow(folder: string, p: string): string {
  const f = stripSlash(folder)
  if (f === '') return p.replace(/^\/+/, '')
  if (p === f) return ''
  const prefix = f.endsWith('/') ? f : `${f}/`
  return p.startsWith(prefix) ? p.slice(prefix.length) : p
}

function joinFolder(root: string, path: string): string {
  if (!path || path === '.') return root
  if (!root) return path
  return root.endsWith('/') ? `${root}${path}` : `${root}/${path}`
}

function statusGroup(status: string): StatusGroup {
  if (status === 'added' || status === 'untracked') return 'new'
  if (status === 'deleted') return 'deleted'
  return 'changed'
}

function makeFile(part: ChangesPart, repo: ChangesRepo, file: FileDiff, folder: string): ChangeFile {
  const work = relBelow(folder, repo.path)
  return {
    part: part.id,
    repo: repo.repo,
    repoName: repo.name,
    worktree: repo.worktree,
    file,
    sub: work ? `${work}/${file.path}` : file.path,
    base: repo.base.ref,
  }
}

export function flatFiles(c: Changes, folder: string): ChangeFile[] {
  const out: ChangeFile[] = []
  for (const part of c.parts) {
    for (const repo of part.repos) {
      for (const file of repo.files) out.push(makeFile(part, repo, file, folder))
    }
  }
  return out
}

export function matches(f: ChangeFile, filter: ChangesFilter): boolean {
  if (filter.repo !== undefined && f.repoName !== filter.repo && f.repo !== filter.repo) return false
  if (filter.part !== undefined && f.part !== filter.part) return false
  if (filter.hidden.has(statusGroup(f.file.status))) return false
  const q = filter.query.trim().toLowerCase()
  if (!q) return true
  const hay = [
    f.part,
    f.repoName,
    f.worktree,
    f.file.path,
    `${f.repoName}/${f.file.path}`,
    `${f.worktree}/${f.file.path}`,
  ]
  return hay.some((s) => s.toLowerCase().includes(q))
}

function emptyNode(): FolderNode {
  return { dirs: new Map(), files: [], filesCount: 0, additions: 0, deletions: 0 }
}

function addFile(root: FolderNode, file: ChangeFile): void {
  const parts = file.file.path.split('/').filter(Boolean)
  const dirs = parts.slice(0, -1)
  let n = root
  n.filesCount++
  n.additions += file.file.additions
  n.deletions += file.file.deletions
  for (const d of dirs) {
    let next = n.dirs.get(d)
    if (!next) {
      next = emptyNode()
      n.dirs.set(d, next)
    }
    n = next
    n.filesCount++
    n.additions += file.file.additions
    n.deletions += file.file.deletions
  }
  const name = parts[parts.length - 1] ?? file.file.path
  n.files.push({ name, file })
}

function compareName(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0
}

function walkFiles(
  root: FolderNode,
  worktree: string,
  depth: number,
  searching: boolean,
  collapsed: ReadonlySet<string>,
  out: ChangeRow[],
): void {
  const dirNames = [...root.dirs.keys()].sort(compareName)
  for (const name of dirNames) {
    let label = name
    let path = name
    let d = root.dirs.get(name) as FolderNode
    while (d.files.length === 0 && d.dirs.size === 1) {
      const next = [...d.dirs.entries()][0]
      if (!next) break
      label += `/${next[0]}`
      path += `/${next[0]}`
      d = next[1]
    }
    const id = `dir/${worktree}/${path}`
    const open = searching || !collapsed.has(id)
    out.push({
      id,
      kind: 'folder',
      name: label,
      depth,
      files: d.filesCount,
      additions: d.additions,
      deletions: d.deletions,
      open,
    })
    if (open) walkFiles(d, worktree, depth + 1, searching, collapsed, out)
  }
  const files = [...root.files].sort((a, b) => compareName(a.name, b.name))
  for (const { name, file } of files) {
    out.push({
      id: `file/${file.worktree}/${file.file.path}`,
      kind: 'file',
      name,
      depth,
      files: 1,
      additions: file.file.additions,
      deletions: file.file.deletions,
      open: false,
      file,
    })
  }
}

function sums(files: ChangeFile[]): { files: number; additions: number; deletions: number } {
  let additions = 0
  let deletions = 0
  for (const f of files) {
    additions += f.file.additions
    deletions += f.file.deletions
  }
  return { files: files.length, additions, deletions }
}

function treeRows(
  files: ChangeFile[],
  worktree: string,
  depth: number,
  searching: boolean,
  collapsed: ReadonlySet<string>,
  out: ChangeRow[],
): void {
  const root = emptyNode()
  for (const file of files) addFile(root, file)
  walkFiles(root, worktree, depth, searching, collapsed, out)
}

type RepoEntry = { repo: ChangesRepo; files: ChangeFile[] }
type PartEntry = { part: ChangesPart; repo: ChangesRepo; files: ChangeFile[] }
type SubCandidate = { part: ChangesPart; repo: ChangesRepo; len: number }

function repoSelected(repo: ChangesRepo, filter: ChangesFilter): boolean {
  if (filter.repo === undefined) return true
  return repo.name === filter.repo || repo.repo === filter.repo
}

function groupFiles(files: ChangeFile[]): Map<string, ChangeFile[]> {
  const map = new Map<string, ChangeFile[]>()
  for (const f of files) {
    const key = `${f.part}\u0000${f.worktree}`
    const list = map.get(key) ?? []
    list.push(f)
    map.set(key, list)
  }
  return map
}

function entriesForPart(
  part: ChangesPart,
  filter: ChangesFilter,
  filesByRepo: Map<string, ChangeFile[]>,
): RepoEntry[] {
  const entries: RepoEntry[] = []
  for (const repo of part.repos) {
    if (!repoSelected(repo, filter)) continue
    const list = filesByRepo.get(`${part.id}\u0000${repo.worktree}`) ?? []
    const matched = list.filter((f) => matches(f, filter))
    if (repo.error === '' && matched.length === 0 && filter.hideClean) continue
    entries.push({ repo, files: matched })
  }
  return entries
}

function repoRow(
  id: string,
  repo: ChangesRepo,
  files: ChangeFile[],
  depth: number,
  searching: boolean,
  collapsed: ReadonlySet<string>,
): ChangeRow {
  const row: ChangeRow = {
    id,
    kind: 'repo',
    name: repo.name,
    depth,
    ...sums(files),
    open: repo.error === '' && (searching || !collapsed.has(id)),
  }
  if (repo.error !== '') row.error = repo.error
  if (repo.note !== '') row.note = repo.note
  return row
}

function showsRepoRows(part: ChangesPart, entries: RepoEntry[]): boolean {
  if (part.repos.length > 1) return true
  return entries.some((e) => e.repo.error !== '' || e.repo.note !== '')
}

function addPartGroup(
  part: ChangesPart,
  entries: RepoEntry[],
  searching: boolean,
  collapsed: ReadonlySet<string>,
  out: ChangeRow[],
): void {
  const id = `part/${part.id}`
  const open = searching || !collapsed.has(id)
  out.push({ id, kind: 'part', name: part.key, depth: 0, ...sums(entries.flatMap((e) => e.files)), open })
  if (!open) return
  const showRepo = showsRepoRows(part, entries)
  for (const entry of entries) {
    if (!showRepo) {
      treeRows(entry.files, entry.repo.worktree, 1, searching, collapsed, out)
      continue
    }
    const row = repoRow(
      `repo/${part.id}/${entry.repo.worktree}`,
      entry.repo,
      entry.files,
      1,
      searching,
      collapsed,
    )
    out.push(row)
    if (!row.open) continue
    treeRows(entry.files, entry.repo.worktree, 2, searching, collapsed, out)
  }
}

function partRows(
  c: Changes,
  filter: ChangesFilter,
  filesByRepo: Map<string, ChangeFile[]>,
  searching: boolean,
  collapsed: ReadonlySet<string>,
): ChangeRow[] {
  const out: ChangeRow[] = []
  for (const part of c.parts) {
    if (filter.part !== undefined && part.id !== filter.part) continue
    const entries = entriesForPart(part, filter, filesByRepo)
    if (entries.length === 0) continue
    addPartGroup(part, entries, searching, collapsed, out)
  }
  return out
}

function collectByRepo(
  c: Changes,
  filter: ChangesFilter,
  filesByRepo: Map<string, ChangeFile[]>,
): Map<string, PartEntry[]> {
  const map = new Map<string, PartEntry[]>()
  for (const part of c.parts) {
    if (filter.part !== undefined && part.id !== filter.part) continue
    for (const entry of entriesForPart(part, filter, filesByRepo)) {
      const list = map.get(entry.repo.name) ?? []
      list.push({ part, repo: entry.repo, files: entry.files })
      map.set(entry.repo.name, list)
    }
  }
  return map
}

function uniqueTexts(values: string[]): string[] {
  return [...new Set(values.filter((v) => v !== ''))]
}

function repoGroupRow(
  name: string,
  entries: PartEntry[],
  searching: boolean,
  collapsed: ReadonlySet<string>,
): ChangeRow {
  const id = `repo/${name}`
  const row: ChangeRow = {
    id,
    kind: 'repo',
    name,
    depth: 0,
    ...sums(entries.flatMap((e) => e.files)),
    open: searching || !collapsed.has(id),
  }
  const errors = uniqueTexts(entries.map((e) => e.repo.error))
  const notes = uniqueTexts(entries.map((e) => e.repo.note))
  if (errors.length > 0) row.error = errors.join('; ')
  if (notes.length > 0) row.note = notes.join('\n')
  return row
}

function addRepoPart(
  entry: PartEntry,
  name: string,
  searching: boolean,
  collapsed: ReadonlySet<string>,
  out: ChangeRow[],
): void {
  if (entry.repo.error !== '' && entry.files.length === 0) return
  const id = `part/${name}/${entry.part.id}`
  const open = searching || !collapsed.has(id)
  out.push({
    id,
    kind: 'part',
    name: entry.part.key,
    depth: 1,
    ...sums(entry.files),
    open,
  })
  if (!open || entry.repo.error !== '') return
  treeRows(entry.files, entry.repo.worktree, 2, searching, collapsed, out)
}

function addRepoGroup(
  name: string,
  entries: PartEntry[],
  searching: boolean,
  collapsed: ReadonlySet<string>,
  out: ChangeRow[],
): void {
  const row = repoGroupRow(name, entries, searching, collapsed)
  out.push(row)
  if (!row.open) return
  for (const entry of entries) addRepoPart(entry, name, searching, collapsed, out)
}

function repoRows(
  c: Changes,
  filter: ChangesFilter,
  filesByRepo: Map<string, ChangeFile[]>,
  searching: boolean,
  collapsed: ReadonlySet<string>,
): ChangeRow[] {
  const out: ChangeRow[] = []
  const byRepo = collectByRepo(c, filter, filesByRepo)
  for (const name of [...byRepo.keys()].sort(compareName)) {
    const entries = byRepo.get(name)
    if (entries) addRepoGroup(name, entries, searching, collapsed, out)
  }
  return out
}

export function changeRows(
  c: Changes,
  folder: string,
  filter: ChangesFilter,
  grouping: Grouping,
  collapsed: ReadonlySet<string>,
): ChangeRow[] {
  const filesByRepo = groupFiles(flatFiles(c, folder))
  const searching = filter.query.trim().length > 0
  if (grouping === 'part') return partRows(c, filter, filesByRepo, searching, collapsed)
  return repoRows(c, filter, filesByRepo, searching, collapsed)
}

function prefixMatchLen(folder: string, repo: ChangesRepo, clean: string): number | undefined {
  const rel = relBelow(folder, repo.path)
  if (rel === '') return 0
  return clean.startsWith(`${rel}/`) ? rel.length : undefined
}

function bestSubRepo(c: Changes, folder: string, clean: string): SubCandidate | undefined {
  let best: SubCandidate | undefined
  for (const part of c.parts) {
    for (const repo of part.repos) {
      const len = prefixMatchLen(folder, repo, clean)
      if (len === undefined) continue
      if (!best || len > best.len) best = { part, repo, len }
    }
  }
  return best
}

export function fileOfSub(c: Changes, folder: string, sub: string): ChangeFile | undefined {
  const clean = sub.replace(/^\/+/, '')
  if (!clean) return undefined
  const best = bestSubRepo(c, folder, clean)
  if (!best) return undefined
  const rel = relBelow(folder, best.repo.path)
  const filePath = rel === '' ? clean : clean.slice(rel.length + 1)
  const file = best.repo.files.find((f) => f.path === filePath)
  if (!file) return undefined
  return makeFile(best.part, best.repo, file, folder)
}

function errorOf(err: unknown): ApiError {
  if (err instanceof ApiError) return err
  return new ApiError('internal', err instanceof Error ? err.message : String(err), 0)
}

// The data and the actions of the changes page.
export class ChangesModel {
  readonly result = signal<Loadable<Changes>>({ state: 'idle' })
  readonly filter = signal<ChangesFilter>(DEFAULT_FILTER)
  readonly grouping = signal<Grouping>('part')
  readonly collapsed = signal<ReadonlySet<string>>(new Set())
  readonly rows: ReadonlySignal<ChangeRow[]> = computed(() => {
    const state = this.result.value
    if (state.state !== 'ready') return []
    return changeRows(
      state.value,
      state.value.folder,
      this.filter.value,
      this.grouping.value,
      this.collapsed.value,
    )
  })

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
    private readonly explorer: ExplorerModel,
  ) {}

  async load(t: Target, signal?: AbortSignal): Promise<void> {
    const root = this.store.root.peek()?.path ?? ''
    const path = joinFolder(root, t.path)
    const parts = t.changes?.parts ?? []
    const input: OpInputs['changes'] = { part: parts }
    if (path) input.path = path
    if (t.changes?.base) input.base = t.changes.base
    const group = t.changes?.group
    if (group === 'part' || group === 'repo') this.grouping.value = group
    this.result.value = { state: 'loading' }
    const opts = signal ? { signal } : {}
    try {
      const value = await this.api.call('changes', input, opts)
      if (signal?.aborted) return
      this.result.value = { state: 'ready', value }
    } catch (err) {
      if (signal?.aborted) return
      if (err instanceof DOMException && err.name === 'AbortError') return
      this.result.value = { state: 'error', error: errorOf(err) }
    }
  }

  select(f: ChangeFile): void {
    const id = this.store.active.peek() ?? this.store.activeTab.peek()?.id
    if (id === undefined) return
    const tab = this.store.tabs.peek().find((t) => t.id === id)
    if (tab?.target.kind !== 'changes') return
    const changes: ChangesSpec = { ...(tab.target.changes ?? { parts: [] }), file: f.sub }
    this.store.retarget(id, { changes })
  }

  private retargetChanges(patch: (c: ChangesSpec) => ChangesSpec): void {
    const id = this.store.active.peek() ?? this.store.activeTab.peek()?.id
    if (id === undefined) return
    const tab = this.store.tabs.peek().find((t) => t.id === id)
    if (tab?.target.kind !== 'changes') return
    this.store.retarget(id, { changes: patch(tab.target.changes ?? { parts: [] }) })
  }

  setGrouping(g: Grouping): void {
    this.grouping.value = g
    this.retargetChanges((c) => ({ ...c, group: g }))
  }

  setBase(base: string | undefined): void {
    this.retargetChanges((c) => {
      const next: ChangesSpec = { ...c }
      if (base === undefined || base === '') delete next.base
      else next.base = base
      return next
    })
  }

  start(): () => void {
    let lastN = this.explorer.changes.peek().n
    let timer: ReturnType<typeof setTimeout> | undefined
    let last = 0
    const run = () => {
      timer = undefined
      const tab = this.store.activeTab.peek()
      if (tab?.target.kind !== 'changes') return
      last = Date.now()
      void this.load(tab.target)
    }
    const stop = effect(() => {
      const c = this.explorer.changes.value
      if (c.n === lastN) return
      lastN = c.n
      const state = this.result.peek()
      const match =
        c.worktree === '' ||
        (state.state === 'ready' &&
          state.value.parts.some((p) => p.repos.some((r) => r.worktree === c.worktree)))
      if (!match) return
      const wait = Math.max(0, MIN_LOAD_MS - (Date.now() - last))
      if (timer !== undefined) return
      if (wait === 0) run()
      else timer = setTimeout(run, wait)
    })
    return () => {
      stop()
      if (timer !== undefined) clearTimeout(timer)
    }
  }
}
