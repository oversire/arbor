import { signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { Base, Commit, CommitDetail, FileDiff } from '../api/types'
import { DEFAULT_DIFF, type Loadable, type Store, type Target } from './store'

export type RangeFile = {
  path: string
  old_path: string
  status: string
  additions: number
  deletions: number
  binary: boolean
  generated: boolean
}

export type RangeHead =
  | { kind: 'commit'; commit: CommitDetail }
  | { kind: 'compare'; base: Base; head: string; commits: Commit[] }

function rangeFile(f: FileDiff): RangeFile {
  return {
    path: f.path,
    old_path: f.old_path,
    status: f.status,
    additions: f.additions,
    deletions: f.deletions,
    binary: f.binary,
    generated: f.generated,
  }
}

function errorOf(err: unknown): ApiError {
  if (err instanceof ApiError) return err
  return new ApiError('internal', err instanceof Error ? err.message : String(err), 0)
}

// The file of the path, else the first file under the folder path, else the first file.
export function pickFile(files: RangeFile[], path: string): RangeFile | undefined {
  const want = path.replace(/^\/+|\/+$/g, '')
  if (!want) return files[0]
  const exact = files.find((f) => f.path === want)
  if (exact) return exact
  const under = files.find((f) => f.path.startsWith(`${want}/`))
  return under ?? files[0]
}

// The diff target of one file on a commit or compare page. It keeps the line and the side.
export function diffTarget(t: Target, file: RangeFile): Target {
  const layout = t.diff?.layout ?? DEFAULT_DIFF.layout
  const out: Target = { kind: 'diff', worktree: t.worktree, path: file.path }
  if (t.kind === 'commit') {
    out.diff = { mode: 'commit', commit: t.ref ?? '', layout }
  } else {
    const base = t.diff?.base
    out.diff = { mode: 'all', layout, ...(base ? { base } : {}) }
    if (t.ref !== undefined) out.ref = t.ref
  }
  if (t.line !== undefined) out.line = t.line
  if (t.side !== undefined) out.side = t.side
  return out
}

// The data and the actions of a commit page and a compare page.
export class RangeModel {
  readonly head = signal<Loadable<RangeHead>>({ state: 'idle' })
  readonly files = signal<RangeFile[]>([])

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
  ) {}

  async load(t: Target, signal?: AbortSignal): Promise<void> {
    this.head.value = { state: 'loading' }
    this.files.value = []
    const opts = signal ? { signal } : {}
    try {
      if (t.kind === 'commit') await this.loadCommit(t, opts)
      else if (t.kind === 'compare') await this.loadCompare(t, opts)
      else return
    } catch (err) {
      if (signal?.aborted) return
      if (err instanceof DOMException && err.name === 'AbortError') return
      this.head.value = { state: 'error', error: errorOf(err) }
    }
  }

  private async loadCommit(t: Target, opts: { signal?: AbortSignal }): Promise<void> {
    const r = await this.api.call('commit show', { worktree: t.worktree, rev: t.ref ?? '' }, opts)
    if (opts.signal?.aborted) return
    const commit: CommitDetail = {
      sha: r.sha,
      parents: r.parents,
      author: r.author,
      author_email: r.author_email,
      authored_at: r.authored_at,
      committer: r.committer,
      committed_at: r.committed_at,
      subject: r.subject,
      body: r.body,
      refs: r.refs,
    }
    this.head.value = { state: 'ready', value: { kind: 'commit', commit } }
    this.files.value = r.files.map(rangeFile)
  }

  private async loadCompare(t: Target, opts: { signal?: AbortSignal }): Promise<void> {
    const base = t.diff?.base
    const r = await this.api.call(
      'diff',
      {
        worktree: t.worktree,
        stat: true,
        mode: 'all',
        ...(base ? { base } : {}),
        ...(t.ref ? { ref: t.ref } : {}),
      },
      opts,
    )
    if (opts.signal?.aborted) return
    this.head.value = {
      state: 'ready',
      value: { kind: 'compare', base: r.base, head: t.ref ?? '', commits: r.commits },
    }
    this.files.value = r.files.map(rangeFile)
  }

  select(path: string): void {
    const id = this.store.active.peek() ?? this.store.activeTab.peek()?.id
    if (id === undefined) return
    const tab = this.store.tabs.peek().find((t) => t.id === id)
    if (tab?.target.kind !== 'commit' && tab?.target.kind !== 'compare') return
    this.store.retarget(id, { path })
  }
}
