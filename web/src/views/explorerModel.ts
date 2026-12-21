import { computed, effect, type ReadonlySignal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { OpInputs } from '../api/ops.gen'
import type { ArborEvent, Branch, Snapshot, Tree, TreeEntry, Worktree } from '../api/types'
import { isFileTarget, type Loadable, type Root, type Scope, type Store, type Target } from '../state/store'

export type NodeKind = 'dir' | 'file' | 'symlink' | 'repo' | 'worktree' | 'group' | 'branch'

export type ExNode = {
  key: string
  kind: NodeKind
  name: string
  // The key of the nearest worktree node (or the root) above the children. A child key is base + "/" + path.
  base: string
  worktree?: string | undefined
  ref?: string | undefined
  // Path below the worktree. For a plain folder (no worktree) it is below the root.
  path: string
  changed: number
  status?: string | undefined
  ignored?: boolean | undefined
  gone?: boolean | undefined
  main?: boolean | undefined
  readOnly?: boolean | undefined
  expandable: boolean
  // Short text after the name, for example the branch.
  detail?: string | undefined
  // Children that the data gives with no read: the worktrees of a group, the branches of a repo.
  kids?: ExNode[] | undefined
}

export type Row = { node: ExNode; depth: number; expanded: boolean }

export type ExplorerData = { root: Root; snapshot: Snapshot; branches?: Branch[]; tree?: Tree }

type Inherit = {
  base: string
  worktree?: string | undefined
  ref?: string | undefined
  readOnly?: boolean | undefined
}

const ROOT_KEY = 'root'
const FILE_KINDS: readonly NodeKind[] = ['file', 'dir', 'symlink']

function isHidden(n: ExNode): boolean {
  return FILE_KINDS.includes(n.kind) && n.changed === 0 && !n.status
}

// Makes the visible rows. A node with `kids` uses them, else `children` gives the loaded children.
export function flatten(
  roots: ExNode[],
  children: (key: string) => ExNode[] | undefined,
  expanded: ReadonlySet<string>,
  changedOnly: boolean,
): Row[] {
  const out: Row[] = []
  const walk = (nodes: ExNode[], depth: number) => {
    for (const node of nodes) {
      if (changedOnly && isHidden(node)) continue
      const open = node.expandable && expanded.has(node.key)
      out.push({ node, depth, expanded: open })
      if (open) walk(node.kids ?? children(node.key) ?? [], depth + 1)
    }
  }
  walk(roots, 0)
  return out
}

export function entryNode(e: TreeEntry, ctx: Inherit): ExNode {
  const holder = e.kind === 'repo' || e.kind === 'worktree'
  const kind: NodeKind = e.kind === 'submodule' ? 'dir' : e.kind
  const worktree = holder ? e.worktree || undefined : ctx.worktree
  const key = `${ctx.base}/${e.path}`
  const node: ExNode = {
    key,
    kind,
    name: e.name,
    base: holder ? key : ctx.base,
    worktree,
    ref: holder ? undefined : ctx.ref,
    path: holder ? '' : e.path,
    changed: e.changed,
    expandable: (kind === 'dir' && e.kind !== 'submodule') || (holder && worktree !== undefined),
  }
  if (e.status) node.status = e.status
  if (e.ignored) node.ignored = true
  if (ctx.readOnly && !holder) node.readOnly = true
  return node
}

function branchText(wt: Worktree): string {
  if (wt.detached) return `detached ${wt.head.slice(0, 7)}`
  return wt.branch ? `⎇ ${wt.branch}` : ''
}

function worktreeName(wt: Worktree, full: boolean): string {
  if (!wt.inside) return wt.path
  if (!full || wt.main) return wt.name
  return wt.id.split('/').slice(-2).join('/')
}

export function worktreeNode(wt: Worktree, parentKey: string, full: boolean): ExNode {
  return {
    key: `${parentKey}/${wt.id}`,
    kind: 'worktree',
    name: worktreeName(wt, full),
    base: `${parentKey}/${wt.id}`,
    worktree: wt.id,
    path: '',
    changed: wt.status?.changed ?? 0,
    gone: wt.gone,
    main: wt.main,
    expandable: !wt.gone,
    detail: branchText(wt),
  }
}

// The main checkout comes first.
function sortWorktrees(list: Worktree[]): Worktree[] {
  return [...list].sort((a, b) => Number(b.main) - Number(a.main) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
}

function worktreeRoots(snap: Snapshot): ExNode[] {
  const byId = new Map(snap.worktrees.map((w) => [w.id, w]))
  const groups = snap.groups.map((g): ExNode => {
    const key = `g:${g.id}`
    const kids = g.worktrees.flatMap((id) => {
      const wt = byId.get(id)
      return wt ? [worktreeNode(wt, key, false)] : []
    })
    return {
      key,
      kind: 'group',
      name: g.name,
      base: key,
      path: '',
      changed: 0,
      expandable: kids.length > 0,
      detail: g.branch,
      kids,
    }
  })
  const repos = snap.repos.map((r): ExNode => {
    const key = `r:${r.id}`
    const kids = sortWorktrees(snap.worktrees.filter((w) => w.repo === r.id)).map((w) =>
      worktreeNode(w, key, true),
    )
    return {
      key,
      kind: 'repo',
      name: r.name,
      base: key,
      path: '',
      changed: 0,
      expandable: kids.length > 0,
      kids,
    }
  })
  return [...groups, ...repos]
}

// The worktree that reads a branch with no worktree of its own.
function readerOf(snap: Snapshot, repo: string): Worktree | undefined {
  return sortWorktrees(snap.worktrees.filter((w) => w.repo === repo && !w.gone))[0]
}

function branchNode(b: Branch, parentKey: string, snap: Snapshot): ExNode {
  const own = snap.worktrees.find((w) => w.id === b.worktree)
  const reader = own ?? readerOf(snap, b.repo)
  return {
    key: `${parentKey}/b:${b.name}`,
    kind: 'branch',
    name: b.name,
    base: `${parentKey}/b:${b.name}`,
    worktree: reader?.id,
    ref: own ? undefined : b.name,
    path: '',
    changed: own?.status?.changed ?? 0,
    gone: own?.gone,
    readOnly: !own,
    expandable: reader !== undefined && !own?.gone,
    detail: own ? (own.main ? 'main checkout' : worktreeName(own, true)) : 'no worktree',
  }
}

function branchRoots(snap: Snapshot, branches: Branch[]): ExNode[] {
  return snap.repos.map((r): ExNode => {
    const key = `r:${r.id}`
    const kids = branches.filter((b) => b.repo === r.id && !b.remote).map((b) => branchNode(b, key, snap))
    return {
      key,
      kind: 'repo',
      name: r.name,
      base: key,
      path: '',
      changed: 0,
      expandable: kids.length > 0,
      kids,
    }
  })
}

function folderRoots(tree: Tree | undefined): ExNode[] {
  if (!tree) return []
  return tree.entries.map((e) => entryNode(e, { base: ROOT_KEY, worktree: tree.worktree || undefined }))
}

export function rootsFor(scope: Scope, data: ExplorerData): ExNode[] {
  switch (scope) {
    case 'folder':
      return folderRoots(data.tree)
    case 'worktrees':
      return worktreeRoots(data.snapshot)
    case 'branches':
      return branchRoots(data.snapshot, data.branches ?? [])
  }
}

export type MoveAction = 'expand' | 'collapse' | 'open' | 'preview'

// Gives the next row index and the action for a key in the tree.
export function moveKey(rows: Row[], index: number, key: string): { index: number; action?: MoveAction } {
  const last = rows.length - 1
  const row = rows[index]
  const at = Math.max(0, Math.min(index, last))
  switch (key) {
    case 'ArrowDown':
      return { index: Math.min(index + 1, last) }
    case 'ArrowUp':
      return { index: Math.max(index - 1, 0) }
    case 'Home':
      return { index: 0 }
    case 'End':
      return { index: Math.max(last, 0) }
    case 'Enter':
      return { index: at, action: 'open' }
    case ' ':
      return { index: at, action: 'preview' }
    case 'ArrowRight':
      if (!row?.node.expandable) return { index: at }
      if (!row.expanded) return { index, action: 'expand' }
      return { index: rows[index + 1] && (rows[index + 1]?.depth ?? 0) > row.depth ? index + 1 : index }
    case 'ArrowLeft':
      if (!row) return { index: at }
      if (row.expanded) return { index, action: 'collapse' }
      return { index: parentIndex(rows, index) }
    default:
      return { index: at }
  }
}

function parentIndex(rows: Row[], index: number): number {
  const depth = rows[index]?.depth ?? 0
  for (let i = index - 1; i >= 0; i--) if ((rows[i]?.depth ?? 0) < depth) return i
  return index
}

function message(err: unknown): string {
  return err instanceof ApiError || err instanceof Error ? err.message : String(err)
}

// The data and the actions of the explorer view.
export class ExplorerModel {
  readonly snapshot = signal<Loadable<Snapshot>>({ state: 'idle' })
  readonly branches = signal<Branch[] | undefined>(undefined)
  readonly rootTree = signal<Tree | undefined>(undefined)
  readonly expanded = signal<ReadonlySet<string>>(new Set())
  readonly loaded = signal<ReadonlyMap<string, ExNode[]>>(new Map())
  readonly focused = signal<string | undefined>(undefined)
  // Counts the change events. worktree is "" when the change can touch each worktree.
  readonly changes = signal({ worktree: '', n: 0 })
  readonly error = signal('')
  readonly roots: ReadonlySignal<ExNode[]>
  readonly rows: ReadonlySignal<Row[]>

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
  ) {
    this.roots = computed(() => {
      const root = this.store.root.value
      const snap = this.snapshot.value
      if (!root || snap.state !== 'ready') return []
      return rootsFor(this.store.scope.value, {
        root,
        snapshot: snap.value,
        ...(this.branches.value ? { branches: this.branches.value } : {}),
        ...(this.rootTree.value ? { tree: this.rootTree.value } : {}),
      })
    })
    this.rows = computed(() =>
      flatten(
        this.roots.value,
        (k) => this.loaded.value.get(k),
        this.expanded.value,
        this.store.changedOnly.value,
      ),
    )
  }

  worktree(id: string): Worktree | undefined {
    const snap = this.snapshot.value
    return snap.state === 'ready' ? snap.value.worktrees.find((w) => w.id === id) : undefined
  }

  // The ids of the worktrees in the group of id, with id first. A worktree that is gone is left out.
  groupOf(id: string): string[] {
    const snap = this.snapshot.value
    if (snap.state !== 'ready') return [id]
    const { worktrees, groups } = snap.value
    const group = groups.find((g) => g.id === worktrees.find((w) => w.id === id)?.group)
    if (!group) return [id]
    const live = new Set(worktrees.filter((w) => !w.gone).map((w) => w.id))
    return [id, ...group.worktrees.filter((w) => w !== id && live.has(w))]
  }

  // Loads the data and watches the worktrees that the view shows. It gives a stop function.
  start(): () => void {
    const watched = computed(() => {
      const ids = new Set<string>()
      for (const r of this.rows.value)
        if (r.expanded && r.node.worktree && !r.node.ref) ids.add(r.node.worktree)
      const tab = this.store.activeTab.value
      if (tab && isFileTarget(tab.target) && tab.target.worktree) ids.add(tab.target.worktree)
      return [...ids].sort()
    })
    const stops = [
      effect(() => {
        if (this.store.scope.value === 'branches' && !this.branches.peek()) void this.loadBranches()
      }),
      effect(() => {
        const f = this.store.revealFolder.value
        if (!f || this.snapshot.peek().state !== 'ready') return
        this.store.revealFolder.value = undefined
        void this.reveal({ kind: 'code', worktree: f.worktree, path: f.path }, true)
      }),
      effect(() => this.api.watch(watched.value, (ev) => void this.onEvent(ev))),
    ]
    void this.refresh().then(() => {
      const t = this.store.activeTab.peek()?.target
      if (t) void this.reveal(t)
    })
    return () => {
      for (const stop of stops) stop()
    }
  }

  async refresh(fresh = false): Promise<void> {
    this.error.value = ''
    if (this.snapshot.peek().state !== 'ready') this.snapshot.value = { state: 'loading' }
    try {
      const snap = await this.api.call('worktree ls', { status: true, ...(fresh ? { fresh: true } : {}) })
      const version = this.store.root.peek()?.version ?? ''
      this.store.root.value = { path: snap.root, kind: snap.root_kind, version }
      this.snapshot.value = { state: 'ready', value: snap }
      this.rootTree.value = await this.api.call('tree', this.rootQuery(snap))
      if (this.branches.peek() || this.store.scope.peek() === 'branches') await this.loadBranches()
      await this.reloadOpen((n) => n !== undefined)
      this.store.message.value = fresh
        ? `Scanned: ${snap.repos.length} repos, ${snap.worktrees.length} worktrees.`
        : ''
    } catch (err) {
      this.fail(err)
    }
  }

  private rootQuery(snap: Snapshot): OpInputs['tree'] {
    const top = snap.root_kind === 'repo' ? snap.worktrees.find((w) => w.id === '.') : undefined
    return top ? { worktree: top.id } : {}
  }

  private async loadBranches(): Promise<void> {
    try {
      this.branches.value = (await this.api.call('branch ls', {})).branches
    } catch (err) {
      this.fail(err)
    }
  }

  private fail(err: unknown): void {
    const text = message(err)
    this.error.value = text
    this.store.message.value = text
    const snap = this.snapshot.peek()
    if (snap.state === 'loading' && err instanceof ApiError)
      this.snapshot.value = { state: 'error', error: err }
  }

  nodeOf(key: string): ExNode | undefined {
    const walk = (nodes: ExNode[]): ExNode | undefined => {
      for (const n of nodes) {
        if (n.key === key) return n
        if (!key.startsWith(`${n.key}/`)) continue
        const hit = walk(n.kids ?? this.loaded.peek().get(n.key) ?? [])
        if (hit) return hit
      }
      return undefined
    }
    return walk(this.roots.peek())
  }

  async toggle(key: string): Promise<void> {
    const node = this.nodeOf(key)
    if (!node?.expandable) return
    if (this.expanded.peek().has(key)) {
      this.setOpen(key, false)
      return
    }
    await this.expand(node)
  }

  private setOpen(key: string, on: boolean): void {
    const next = new Set(this.expanded.peek())
    if (on) next.add(key)
    else next.delete(key)
    this.expanded.value = next
  }

  private async expand(node: ExNode): Promise<void> {
    this.setOpen(node.key, true)
    if (!node.kids) await this.load(node)
  }

  private async load(node: ExNode): Promise<void> {
    const input: OpInputs['tree'] = {}
    if (node.worktree) input.worktree = node.worktree
    if (node.path) input.path = node.path
    if (node.ref) input.ref = node.ref
    try {
      const tree = await this.api.call('tree', input)
      const ctx: Inherit = {
        base: node.base,
        worktree: node.worktree,
        ref: node.ref,
        readOnly: node.readOnly,
      }
      const kids = tree.entries.map((e) => entryNode(e, ctx))
      this.loaded.value = new Map(this.loaded.peek()).set(node.key, kids)
    } catch (err) {
      this.fail(err)
    }
  }

  // Reads again the children of each open node that matches.
  private async reloadOpen(match: (n: ExNode | undefined) => boolean): Promise<void> {
    const jobs: Promise<void>[] = []
    for (const key of this.loaded.peek().keys()) {
      const node = this.nodeOf(key)
      if (node && this.expanded.peek().has(key) && match(node)) jobs.push(this.load(node))
    }
    await Promise.all(jobs)
  }

  async refreshWorktree(id: string): Promise<void> {
    try {
      const st = await this.api.call('status', { worktree: id })
      const snap = this.snapshot.peek()
      if (snap.state === 'ready') {
        const worktrees = snap.value.worktrees.map((w) => (w.id === id ? { ...w, status: st } : w))
        this.snapshot.value = { state: 'ready', value: { ...snap.value, worktrees } }
      }
    } catch (err) {
      this.fail(err)
    }
    await this.reloadOpen((n) => n?.worktree === id && !n.ref)
  }

  private noteChange(worktree: string): void {
    this.changes.value = { worktree, n: this.changes.peek().n + 1 }
  }

  private async onEvent(ev: ArborEvent): Promise<void> {
    if (ev.kind === 'worktree.changed' && ev.worktree) {
      this.noteChange(ev.worktree)
      await this.refreshWorktree(ev.worktree)
    } else if (ev.kind === 'scan.changed' || ev.kind === 'resync') {
      this.noteChange('')
      await this.refresh()
    }
  }

  // Opens the nodes from the top to the file, and focuses the file. dir tells that the path is a folder.
  async reveal(t: Target, dir = false): Promise<void> {
    const chain = this.revealChain(t)
    if (!chain) return
    const keys = [...chain.keys]
    const parts = t.path.split('/').filter(Boolean)
    const at = (n: number) => `${chain.base}/${parts.slice(0, n).join('/')}`
    for (let n = 1; n < parts.length + (dir ? 1 : 0); n++) keys.push(at(n))
    for (const key of keys) {
      const node = this.nodeOf(key)
      if (node?.expandable && !this.expanded.peek().has(key)) await this.expand(node)
    }
    this.focused.value = parts.length ? at(parts.length) : chain.base
  }

  // The keys to open on the way to the worktree of t, and the key of that worktree.
  private revealChain(t: Target): { keys: string[]; base: string } | undefined {
    switch (this.store.scope.peek()) {
      case 'folder':
        return this.folderChain(t)
      case 'worktrees':
        return this.findChain(this.roots.peek(), (n) => n.kind === 'worktree' && n.worktree === t.worktree)
      case 'branches':
        return this.findChain(
          this.roots.peek(),
          (n) => n.kind === 'branch' && n.worktree === t.worktree && (n.ref ?? '') === (t.ref ?? ''),
        )
    }
  }

  private folderChain(t: Target): { keys: string[]; base: string } | undefined {
    if (t.ref) return undefined
    if (!t.worktree || t.worktree === '.') return { keys: [], base: ROOT_KEY }
    if (t.worktree.startsWith('/')) return undefined
    const keys: string[] = []
    const parts = t.worktree.split('/')
    for (const i of parts.keys()) keys.push(`${ROOT_KEY}/${parts.slice(0, i + 1).join('/')}`)
    return { keys, base: `${ROOT_KEY}/${t.worktree}` }
  }

  private findChain(
    nodes: ExNode[],
    hit: (n: ExNode) => boolean,
    trail: string[] = [],
  ): { keys: string[]; base: string } | undefined {
    for (const n of nodes) {
      if (hit(n)) return { keys: [...trail, n.key], base: n.key }
      const found = n.kids && this.findChain(n.kids, hit, [...trail, n.key])
      if (found) return found
    }
    return undefined
  }

  // The target that a file node opens. A file below the root folder has no worktree.
  targetFor(n: ExNode): Target | undefined {
    if (n.kind !== 'file') return undefined
    const t: Target = { kind: n.status ? 'diff' : 'code', worktree: n.worktree ?? '', path: n.path }
    if (n.ref) t.ref = n.ref
    return t
  }

  isSelected(n: ExNode, active: Target | undefined): boolean {
    return (
      active !== undefined &&
      n.kind === 'file' &&
      (n.worktree ?? '') === active.worktree &&
      n.path === active.path &&
      (n.ref ?? '') === (active.ref ?? '')
    )
  }

  // A click or a key on a row. A file opens, any other node opens or closes.
  async activate(n: ExNode, preview: boolean): Promise<void> {
    this.focused.value = n.key
    const t = this.targetFor(n)
    if (t) this.store.open(t, { preview })
    else await this.toggle(n.key)
  }
}
