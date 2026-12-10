import type { ApiClient } from '../api/client'
import type { FileDiff } from '../api/types'
import { DEFAULT_DIFF, type DiffSpec, type Store, type Target } from '../state/store'
import type { Command, Services } from '../workbench/registry'

// The changed file after (by 1) or before (by -1) the path. The list wraps. An unknown path starts at an end.
export function neighbor(files: Pick<FileDiff, 'path'>[], path: string, by: 1 | -1): string | undefined {
  const n = files.length
  const at = files.findIndex((f) => f.path === path)
  return files[at < 0 ? (by > 0 ? 0 : n - 1) : (at + by + n) % n]?.path
}

// The target of the changed file next to t, with the diff settings of t.
async function stepTarget(api: ApiClient, t: Target, by: 1 | -1): Promise<Target | undefined> {
  const spec = { ...DEFAULT_DIFF, ...t.diff }
  const d = await api.call('diff', {
    worktree: t.worktree,
    stat: true,
    mode: spec.mode,
    ...(spec.base ? { base: spec.base } : {}),
    ...(spec.commit ? { commit: spec.commit } : {}),
    ...(t.ref ? { ref: t.ref } : {}),
  })
  const path = neighbor(d.files, t.path, by)
  if (path === undefined) return undefined
  const target: Target = { kind: 'diff', worktree: t.worktree, path }
  if (t.ref) target.ref = t.ref
  if (t.diff) target.diff = t.diff
  return target
}

const kindIs = (kind: 'code' | 'diff') => (s: Store) => s.activeTab.value?.target.kind === kind

// The commands of the code view and the diff view.
export function diffCommands(sv: Services): Command[] {
  const { api, active } = sv
  const inDiff = kindIs('diff')

  const mode = (id: DiffSpec['mode'], title: string): Command => ({
    id: `diff.mode.${id}`,
    title,
    op: 'diff',
    when: inDiff,
    run: (s) => s.setDiff({ mode: id }),
  })

  const hunk = (id: string, title: string, keys: string, by: 1 | -1): Command => ({
    id,
    title,
    keys,
    when: inDiff,
    run: () => active.get()?.hunk?.(by),
  })

  // Opens the next or the previous changed file, with the same diff settings.
  const file = (id: string, title: string, keys: string, by: 1 | -1): Command => ({
    id,
    title,
    keys,
    op: 'diff',
    when: inDiff,
    run: async (s) => {
      const t = s.activeTab.peek()?.target
      const next = t?.kind === 'diff' ? await stepTarget(api, t, by) : undefined
      if (next) s.open(next)
    },
  })

  const reopen = (id: string, title: string, kind: 'code' | 'diff', op: Command['op']): Command => ({
    id,
    title,
    ...(op ? { op } : {}),
    when: kindIs(kind === 'diff' ? 'code' : 'diff'),
    run: (s) => {
      const t = s.activeTab.peek()?.target
      if (!t) return
      const next: Target = { kind, worktree: t.worktree, path: t.path }
      const line = s.cursor.peek()?.line ?? t.line
      if (t.ref) next.ref = t.ref
      if (line !== undefined) next.line = line
      if (kind === 'diff' && t.diff) next.diff = t.diff
      s.open(next)
    },
  })

  return [
    reopen('diff.open', 'Show the diff of this file', 'diff', 'diff'),
    reopen('code.open', 'Show the code of this file', 'code', 'file read'),
    {
      id: 'diff.layout.toggle',
      title: 'Split the diff',
      when: inDiff,
      run: (s) => {
        const layout = s.activeTab.peek()?.target.diff?.layout
        s.setDiff({ layout: layout === 'split' ? 'unified' : 'split' })
      },
    },
    mode('all', 'Show all changes'),
    mode('commits', 'Show commits only'),
    mode('uncommitted', 'Show uncommitted changes'),
    hunk('hunk.next', 'Go to the next change', 'n', 1),
    hunk('hunk.prev', 'Go to the previous change', 'p', -1),
    file('file.next', 'Go to the next changed file', 'j', 1),
    file('file.prev', 'Go to the previous changed file', 'k', -1),
  ]
}
