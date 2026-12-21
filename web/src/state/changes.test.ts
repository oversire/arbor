import { signal } from '@preact/signals'
import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import type { Changes, ChangesPart, ChangesRepo, FileDiff } from '../api/types'
import {
  type ChangeFile,
  type ChangesFilter,
  ChangesModel,
  changeRows,
  fileOfSub,
  flatFiles,
  matches,
} from './changes'
import { createStore, type Target } from './store'

function file(path: string, o: Partial<FileDiff> = {}): FileDiff {
  return {
    path,
    old_path: '',
    status: 'modified',
    old_mode: '100644',
    new_mode: '100644',
    binary: false,
    generated: false,
    truncated: false,
    additions: 1,
    deletions: 0,
    hunks: [],
    ...o,
  }
}

function repo(o: Partial<ChangesRepo> & { worktree: string; name: string; path: string }): ChangesRepo {
  const files = o.files ?? []
  const stats = o.stats ?? {
    files: files.length,
    additions: files.reduce((n, f) => n + f.additions, 0),
    deletions: files.reduce((n, f) => n + f.deletions, 0),
  }
  return {
    repo: o.repo ?? o.name,
    branch: 'feature',
    head: 'abc',
    detached: false,
    main: false,
    base: { ref: 'main', commit: 'aaa', merge_base: 'aaa' },
    note: '',
    ahead: 0,
    behind: 0,
    dirty: false,
    error: '',
    ...o,
    stats,
    files,
  }
}

function part(
  o: Partial<ChangesPart> & { id: string; name: string; key: string; path: string; repos: ChangesRepo[] },
): ChangesPart {
  const repos = o.repos
  return {
    group: true,
    stats: {
      files: repos.reduce((n, r) => n + r.stats.files, 0),
      additions: repos.reduce((n, r) => n + r.stats.additions, 0),
      deletions: repos.reduce((n, r) => n + r.stats.deletions, 0),
    },
    ...o,
    repos,
  }
}

function fixture(): Changes {
  const t1cli = part({
    id: '.wt/t1',
    name: 't1',
    key: 'T1',
    path: '/ws/.wt/t1',
    repos: [
      repo({
        worktree: '.wt/t1/cli',
        name: 'cli',
        path: '/ws/.wt/t1/cli',
        branch: 't1',
        ahead: 1,
        files: [
          file('a.go', { status: 'modified', additions: 2, deletions: 1 }),
          file('sub/deep/b.go', { status: 'added', additions: 5, deletions: 0 }),
        ],
      }),
      repo({
        worktree: '.wt/t1/app',
        name: 'app',
        path: '/ws/.wt/t1/app',
        base: { ref: 'dev', commit: 'ddd', merge_base: 'aaa' },
        dirty: true,
        files: [
          file('x.ts', { status: 'untracked', additions: 3, deletions: 0 }),
          file('gone.go', { status: 'deleted', additions: 0, deletions: 4 }),
        ],
      }),
    ],
  })
  const t2cli = part({
    id: '.wt/t2',
    name: 't2',
    key: 'T2',
    path: '/ws/.wt/t2',
    repos: [
      repo({
        worktree: '.wt/t2/cli',
        name: 'cli',
        path: '/ws/.wt/t2/cli',
        behind: 2,
        files: [file('a.go', { status: 'modified', additions: 1, deletions: 1 })],
      }),
    ],
  })
  const solo = part({
    id: 'solo',
    name: 'solo',
    key: 'SOLO',
    path: '/ws/solo',
    group: false,
    repos: [repo({ worktree: 'solo', name: 'solo', path: '/ws/solo', files: [] })],
  })
  const parts = [t1cli, t2cli, solo]
  return {
    folder: '/ws',
    base: '',
    parts,
    missing: [],
    stats: {
      files: parts.reduce((n, p) => n + p.stats.files, 0),
      additions: parts.reduce((n, p) => n + p.stats.additions, 0),
      deletions: parts.reduce((n, p) => n + p.stats.deletions, 0),
    },
  }
}

const allVisible: ChangesFilter = { query: '', hidden: new Set(), hideClean: false }
const cleanHidden: ChangesFilter = { query: '', hidden: new Set(), hideClean: true }

describe('flatFiles', () => {
  it('tags each file with its part, repo, worktree, sub and base', () => {
    const files = flatFiles(fixture(), '/ws')
    expect(files).toHaveLength(5)
    const first = files[0] as ChangeFile
    expect(first.part).toBe('.wt/t1')
    expect(first.repo).toBe('cli')
    expect(first.repoName).toBe('cli')
    expect(first.worktree).toBe('.wt/t1/cli')
    expect(first.file.path).toBe('a.go')
    expect(first.sub).toBe('.wt/t1/cli/a.go')
    expect(first.base).toBe('main')
    const app = files.find((f) => f.worktree === '.wt/t1/app' && f.file.path === 'x.ts')
    expect(app?.sub).toBe('.wt/t1/app/x.ts')
    expect(app?.base).toBe('dev')
  })
})

describe('matches', () => {
  const files = flatFiles(fixture(), '/ws')
  const byPath = (p: string, worktree = '.wt/t1/cli') =>
    files.find((f) => f.worktree === worktree && f.file.path === p) as ChangeFile
  it('filters by repo', () => {
    const filter = { ...allVisible, repo: 'app' }
    expect(files.filter((f) => matches(f, filter)).map((f) => f.file.path)).toEqual(['x.ts', 'gone.go'])
  })
  it('filters by part', () => {
    const filter = { ...allVisible, part: '.wt/t2' }
    expect(files.filter((f) => matches(f, filter)).map((f) => f.worktree)).toEqual(['.wt/t2/cli'])
  })
  it('filters by each status group', () => {
    const hiddenNew = { ...allVisible, hidden: new Set(['new'] as const) }
    expect(matches(byPath('a.go'), hiddenNew)).toBe(true)
    expect(matches(byPath('sub/deep/b.go'), hiddenNew)).toBe(false)
    expect(matches(byPath('x.ts', '.wt/t1/app'), hiddenNew)).toBe(false)
    const hiddenChanged = { ...allVisible, hidden: new Set(['changed'] as const) }
    expect(matches(byPath('a.go'), hiddenChanged)).toBe(false)
    expect(matches(byPath('gone.go', '.wt/t1/app'), hiddenChanged)).toBe(true)
    const hiddenDeleted = { ...allVisible, hidden: new Set(['deleted'] as const) }
    expect(matches(byPath('gone.go', '.wt/t1/app'), hiddenDeleted)).toBe(false)
    expect(matches(byPath('a.go'), hiddenDeleted)).toBe(true)
    expect(matches({ ...byPath('a.go'), file: file('z', { status: 'renamed' }) }, hiddenChanged)).toBe(false)
  })
  it('filters by search text, case does not matter', () => {
    expect(matches(byPath('a.go'), { ...allVisible, query: 'A.GO' })).toBe(true)
    expect(matches(byPath('sub/deep/b.go'), { ...allVisible, query: 'DEEP/B' })).toBe(true)
    expect(matches(byPath('a.go'), { ...allVisible, query: 'nope' })).toBe(false)
  })
  it('combines the filters', () => {
    const filter: ChangesFilter = {
      repo: 'cli',
      part: '.wt/t1',
      query: 'a.go',
      hidden: new Set(['new']),
      hideClean: false,
    }
    expect(files.filter((f) => matches(f, filter)).map((f) => f.sub)).toEqual(['.wt/t1/cli/a.go'])
  })
})

describe('changeRows by part', () => {
  it('puts part rows first, leaves out repo rows for one repo, and joins folder chains', () => {
    const rows = changeRows(fixture(), '/ws', allVisible, 'part', new Set())
    expect(rows[0]).toMatchObject({ id: 'part/.wt/t1', kind: 'part', name: 'T1', depth: 0, open: true })
    expect(rows.slice(0, 2).map((r) => r.kind)).toEqual(['part', 'repo'])
    expect(rows.filter((r) => r.kind === 'repo').map((r) => r.name)).toEqual(['cli', 'app'])
    const t2 = rows.findIndex((r) => r.id === 'part/.wt/t2')
    expect(rows[t2 + 1]).toMatchObject({ id: 'file/.wt/t2/cli/a.go', kind: 'file', depth: 1 })
    const folder = rows.find((r) => r.id === 'dir/.wt/t1/cli/sub/deep')
    expect(folder).toMatchObject({ kind: 'folder', name: 'sub/deep', files: 1 })
    const file = rows.find((r) => r.id === 'file/.wt/t1/cli/sub/deep/b.go')
    expect(file).toMatchObject({ kind: 'file', name: 'b.go', depth: (folder?.depth ?? 0) + 1 })
    expect(file?.file?.sub).toBe('.wt/t1/cli/sub/deep/b.go')
    const repoRow = rows.find((r) => r.id === 'repo/.wt/t1/.wt/t1/app')
    expect(repoRow).toMatchObject({ kind: 'repo', name: 'app' })
  })
  it('hides children of a collapsed id', () => {
    const rows = changeRows(fixture(), '/ws', allVisible, 'part', new Set(['part/.wt/t1']))
    expect(rows.find((r) => r.kind === 'repo' && r.name === 'cli')).toBeUndefined()
    const collapsedFolder = changeRows(
      fixture(),
      '/ws',
      allVisible,
      'part',
      new Set(['dir/.wt/t1/cli/sub/deep']),
    )
    expect(collapsedFolder.find((r) => r.id === 'dir/.wt/t1/cli/sub/deep')?.open).toBe(false)
    expect(collapsedFolder.find((r) => r.id === 'file/.wt/t1/cli/sub/deep/b.go')).toBeUndefined()
  })
  it('opens all folders with a search', () => {
    const filter = { ...cleanHidden, query: 'b.go' }
    const collapsed = new Set(['part/.wt/t1', 'repo/.wt/t1/cli', 'dir/.wt/t1/cli/sub/deep'])
    const rows = changeRows(fixture(), '/ws', filter, 'part', collapsed)
    for (const row of rows) if (row.kind !== 'file') expect(row.open).toBe(true)
    expect(rows.some((r) => r.id === 'file/.wt/t1/cli/sub/deep/b.go')).toBe(true)
  })
})

describe('changeRows by repo', () => {
  it('puts repo rows by name and part rows under each repo', () => {
    const rows = changeRows(fixture(), '/ws', allVisible, 'repo', new Set())
    const repoRows = rows.filter((r) => r.kind === 'repo')
    expect(repoRows.map((r) => r.name)).toEqual(['app', 'cli', 'solo'])
    expect(rows[0]?.id).toBe('repo/app')
    const cliPart = rows.find((r) => r.id === 'part/cli/.wt/t1')
    expect(cliPart).toMatchObject({ kind: 'part', name: 'T1', depth: 1 })
    expect(rows.some((r) => r.id === 'part/cli/.wt/t2')).toBe(true)
    expect(rows.some((r) => r.id === 'part/app/.wt/t1')).toBe(true)
  })
  it('hides parts when a repo row is collapsed', () => {
    const rows = changeRows(fixture(), '/ws', allVisible, 'repo', new Set(['repo/cli']))
    expect(rows.some((r) => r.id === 'part/cli/.wt/t1')).toBe(false)
    expect(rows.some((r) => r.id === 'part/app/.wt/t1')).toBe(true)
  })
})

describe('changeRows special repos', () => {
  it('hideClean leaves out a repo with no files', () => {
    expect(
      changeRows(fixture(), '/ws', cleanHidden, 'part', new Set()).some((r) => r.id === 'part/solo'),
    ).toBe(false)
    expect(
      changeRows(fixture(), '/ws', allVisible, 'part', new Set()).some((r) => r.id === 'part/solo'),
    ).toBe(true)
  })
  it('gives one row with error for a repo with error', () => {
    const c: Changes = {
      folder: '/ws',
      base: '',
      parts: [
        part({
          id: '.wt/e',
          name: 'e',
          key: 'E',
          path: '/ws/.wt/e',
          repos: [
            repo({
              worktree: '.wt/e/cli',
              name: 'cli',
              path: '/ws/.wt/e/cli',
              error: 'unknown revision nope',
              files: [],
            }),
          ],
        }),
      ],
      missing: [],
      stats: { files: 0, additions: 0, deletions: 0 },
    }
    const rows = changeRows(c, '/ws', cleanHidden, 'part', new Set())
    const repoRows = rows.filter((r) => r.kind === 'repo')
    expect(repoRows).toHaveLength(1)
    expect(repoRows[0]).toMatchObject({ id: 'repo/.wt/e/.wt/e/cli', error: 'unknown revision nope' })
  })
  it('gives a row with the note of a repo', () => {
    const c: Changes = {
      folder: '/ws',
      base: 'checkout',
      parts: [
        part({
          id: '.wt/n',
          name: 'n',
          key: 'N',
          path: '/ws/.wt/n',
          repos: [
            repo({
              worktree: '.wt/n/cli',
              name: 'cli',
              path: '/ws/.wt/n/cli',
              note: 'cli has no main checkout. Arbor uses the base main.',
              files: [file('a.go')],
            }),
          ],
        }),
      ],
      missing: [],
      stats: { files: 1, additions: 1, deletions: 0 },
    }
    const rows = changeRows(c, '/ws', cleanHidden, 'part', new Set())
    const row = rows.find((r) => r.kind === 'repo')
    expect(row?.note).toBe('cli has no main checkout. Arbor uses the base main.')
  })
})

describe('fileOfSub', () => {
  it('finds the file with the longest worktree prefix at a slash', () => {
    const c = fixture()
    expect(fileOfSub(c, '/ws', '.wt/t1/cli/a.go')?.file.path).toBe('a.go')
    expect(fileOfSub(c, '/ws', '.wt/t1/cli/sub/deep/b.go')?.file.path).toBe('sub/deep/b.go')
    const tricky: Changes = {
      folder: '/ws',
      base: '',
      parts: [
        part({
          id: '.wt/t1',
          name: 't1',
          key: 'T1',
          path: '/ws/.wt/t1',
          repos: [
            repo({
              worktree: '.wt/t1/c',
              name: 'c',
              path: '/ws/.wt/t1/c',
              files: [file('li/a.go')],
            }),
            repo({
              worktree: '.wt/t1/cli',
              name: 'cli',
              path: '/ws/.wt/t1/cli',
              files: [file('a.go')],
            }),
          ],
        }),
      ],
      missing: [],
      stats: { files: 2, additions: 2, deletions: 0 },
    }
    const found = fileOfSub(tricky, '/ws', '.wt/t1/cli/a.go')
    expect(found?.worktree).toBe('.wt/t1/cli')
    expect(found?.file.path).toBe('a.go')
    expect(fileOfSub(c, '/ws', 'nope/a.go')).toBeUndefined()
  })
})

function memory(): Storage {
  const data = new Map<string, string>()
  return {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: (k) => data.get(k) ?? null,
    key: (i) => [...data.keys()][i] ?? null,
    removeItem: (k) => void data.delete(k),
    setItem: (k, v) => void data.set(k, v),
  }
}

describe('ChangesModel', () => {
  function setup() {
    const calls: string[] = []
    const impl: typeof fetch = async (input) => {
      const url = String(input)
      calls.push(url)
      return new Response(JSON.stringify(fixture()), { status: 200 })
    }
    const api = new ApiClient({ token: 't', fetch: impl })
    const store = createStore({ storage: memory() })
    store.root.value = { path: '/ws', kind: 'folder', version: 'dev' }
    const explorer = { changes: signal({ worktree: '', n: 0 }) } as never
    return { model: new ChangesModel(api, store, explorer), store, calls }
  }
  it('load sends path, each part and base', async () => {
    const { model, calls } = setup()
    const target: Target = {
      kind: 'changes',
      worktree: '',
      path: '.wt/t1',
      changes: { parts: ['.wt/t1', '.wt/t2'], base: 'checkout' },
    }
    await model.load(target)
    expect(calls).toHaveLength(1)
    const q = new URLSearchParams(calls[0]?.split('?')[1] ?? '')
    expect(q.get('path')).toBe('/ws/.wt/t1')
    expect(q.getAll('part')).toEqual(['.wt/t1', '.wt/t2'])
    expect(q.get('base')).toBe('checkout')
    expect(model.result.value.state).toBe('ready')
  })
  it('select calls retarget and keeps the tab id', async () => {
    const { model, store } = setup()
    const target: Target = {
      kind: 'changes',
      worktree: '',
      path: '.wt/t1',
      changes: { parts: ['.wt/t1'] },
    }
    store.open(target)
    const id = store.active.peek()
    await model.load(target)
    const f = flatFiles(fixture(), '/ws')[0] as ChangeFile
    model.select(f)
    expect(store.active.peek()).toBe(id)
    expect(store.tabs.value).toHaveLength(1)
    expect(store.activeTab.value?.target.changes?.file).toBe(f.sub)
  })
  it('setGrouping changes the target and keeps the tab id', () => {
    const { model, store } = setup()
    store.open({ kind: 'changes', worktree: '', path: '.wt/t1', changes: { parts: [] } })
    const id = store.active.peek()
    model.setGrouping('repo')
    expect(store.active.peek()).toBe(id)
    expect(store.activeTab.value?.target.changes?.group).toBe('repo')
    expect(model.grouping.value).toBe('repo')
    model.setBase('checkout')
    expect(store.activeTab.value?.target.changes?.base).toBe('checkout')
  })
})
