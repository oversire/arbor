import { describe, expect, it } from 'vitest'
import type { ApiClient } from '../api/client'
import type { Branch, Group, Repo, Snapshot, Tree, TreeEntry, Worktree } from '../api/types'
import { createStore } from '../state/store'
import { type ExNode, ExplorerModel, entryNode, flatten, moveKey, type Row, rootsFor } from './explorerModel'

const entry = (
  path: string,
  kind: TreeEntry['kind'] = 'file',
  extra: Partial<TreeEntry> = {},
): TreeEntry => ({
  name: path.split('/').pop() ?? path,
  path,
  kind,
  status: '',
  worktree: '',
  changed: 0,
  ignored: false,
  ...extra,
})

const repo = (id: string, worktrees = 1): Repo => ({
  id,
  name: id,
  path: `/r/${id}`,
  common_dir: `/r/${id}/.git`,
  base: 'main',
  inside: true,
  worktrees,
})

const wt = (id: string, repoId: string, extra: Partial<Worktree> = {}): Worktree => ({
  id,
  repo: repoId,
  name: id.split('/').pop() ?? id,
  path: id.startsWith('/') ? id : `/r/${id}`,
  branch: 'main',
  head: 'abcdef0123',
  group: '',
  nested_in: '',
  lock_reason: '',
  main: false,
  detached: false,
  locked: false,
  prunable: false,
  gone: false,
  inside: true,
  ...extra,
})

const group = (id: string, worktrees: string[]): Group => ({
  id,
  name: id.replace('.wt/', ''),
  path: `/r/${id}`,
  branch: 'b',
  worktrees,
})

const snap = (extra: Partial<Snapshot> = {}): Snapshot => ({
  root: '/r',
  root_kind: 'folder',
  scanned_at: '',
  repos: [],
  groups: [],
  worktrees: [],
  ...extra,
})

const tree = (entries: TreeEntry[], worktree = ''): Tree => ({
  worktree,
  path: '',
  ref: '',
  base: '',
  entries,
})
const root = { path: '/r', kind: 'folder' as const, version: 'dev' }

describe('flatten', () => {
  const dir = (key: string, extra: Partial<ExNode> = {}): ExNode => ({
    key,
    kind: 'dir',
    name: key,
    base: 'root',
    path: key,
    changed: 0,
    expandable: true,
    ...extra,
  })
  const file = (key: string, extra: Partial<ExNode> = {}): ExNode => ({
    key,
    kind: 'file',
    name: key,
    base: 'root',
    path: key,
    changed: 0,
    expandable: false,
    ...extra,
  })
  const children: Record<string, ExNode[]> = {
    a: [dir('a/b'), file('a/x', { status: 'M' })],
    'a/b': [file('a/b/y')],
  }

  it('walks nested open nodes', () => {
    const rows = flatten([dir('a'), file('z')], (k) => children[k], new Set(['a', 'a/b']), false)
    expect(rows.map((r) => `${r.depth}:${r.node.key}:${r.expanded}`)).toEqual([
      '0:a:true',
      '1:a/b:true',
      '2:a/b/y:false',
      '1:a/x:false',
      '0:z:false',
    ])
  })

  it('hides a closed node children', () => {
    const rows = flatten([dir('a')], (k) => children[k], new Set(), false)
    expect(rows).toHaveLength(1)
  })

  it('hides the entries with no change in changed only mode', () => {
    const rows = flatten([dir('a', { changed: 1 }), file('z')], (k) => children[k], new Set(['a']), true)
    expect(rows.map((r) => r.node.key)).toEqual(['a', 'a/x'])
  })

  it('uses the kids of a node first', () => {
    const rows = flatten([dir('g', { kids: [file('k')] })], () => undefined, new Set(['g']), false)
    expect(rows.map((r) => r.node.key)).toEqual(['g', 'k'])
  })
})

describe('entryNode', () => {
  it('gives a repo entry its worktree and a clean path', () => {
    const n = entryNode(entry('cli', 'repo', { worktree: 'cli' }), { base: 'root' })
    expect(n).toMatchObject({ kind: 'repo', worktree: 'cli', path: '', base: 'root/cli', expandable: true })
  })

  it('keeps a symlink closed and a plain dir open to read', () => {
    expect(entryNode(entry('l', 'symlink'), { base: 'root' }).expandable).toBe(false)
    expect(entryNode(entry('.wt', 'dir'), { base: 'root' })).toMatchObject({
      expandable: true,
      worktree: undefined,
    })
  })

  it('marks the entries of a ref as read only', () => {
    expect(entryNode(entry('a.go'), { base: 'b', worktree: 'w', ref: 'x', readOnly: true })).toMatchObject({
      readOnly: true,
      ref: 'x',
      worktree: 'w',
    })
  })
})

describe('rootsFor', () => {
  it('folder scope of a repo root lists the entries of worktree .', () => {
    const t = tree([entry('cmd', 'dir'), entry('a.go', 'file', { status: 'M' })], '.')
    const roots = rootsFor('folder', { root: { ...root, kind: 'repo' }, snapshot: snap(), tree: t })
    expect(roots.map((n) => [n.key, n.worktree, n.status])).toEqual([
      ['root/cmd', '.', undefined],
      ['root/a.go', '.', 'M'],
    ])
  })

  it('folder scope of a folder root lists plain entries and repos', () => {
    const t = tree([entry('.wt', 'dir'), entry('cli', 'repo', { worktree: 'cli' })])
    const roots = rootsFor('folder', { root, snapshot: snap(), tree: t })
    expect(roots.map((n) => [n.name, n.worktree])).toEqual([
      ['.wt', undefined],
      ['cli', 'cli'],
    ])
  })

  it('folder scope with no tree gives no root', () => {
    expect(rootsFor('folder', { root, snapshot: snap() })).toEqual([])
  })

  const data = snap({
    repos: [repo('cli', 3)],
    groups: [group('.wt/t1', ['.wt/t1/cli'])],
    worktrees: [
      wt('.wt/t1/cli', 'cli', { group: '.wt/t1' }),
      wt('cli/.claude/wt', 'cli', { inside: true }),
      wt('cli', 'cli', { main: true }),
      wt('/out/side', 'cli', { inside: false, gone: true }),
    ],
  })

  it('worktrees scope lists the groups, then the repos with the main checkout first', () => {
    const roots = rootsFor('worktrees', { root, snapshot: data })
    expect(roots.map((n) => n.key)).toEqual(['g:.wt/t1', 'r:cli'])
    expect(roots[0]?.kids?.map((n) => n.name)).toEqual(['cli'])
    expect(roots[1]?.kids?.map((n) => [n.name, n.main ?? false])).toEqual([
      ['cli', true],
      ['t1/cli', false],
      ['/out/side', false],
      ['.claude/wt', false],
    ])
  })

  it('worktrees scope: a gone worktree cannot expand', () => {
    const roots = rootsFor('worktrees', { root, snapshot: data })
    const gone = roots[1]?.kids?.find((n) => n.gone)
    expect(gone).toMatchObject({ expandable: false, name: '/out/side' })
  })

  it('branches scope: a branch with no worktree is read only', () => {
    const branches: Branch[] = [
      {
        repo: 'cli',
        name: 'main',
        head: '',
        upstream: '',
        worktree: 'cli',
        subject: '',
        remote: false,
        ahead: 0,
        behind: 0,
        committed_at: '',
      },
      {
        repo: 'cli',
        name: 'old',
        head: '',
        upstream: '',
        worktree: '',
        subject: '',
        remote: false,
        ahead: 0,
        behind: 0,
        committed_at: '',
      },
      {
        repo: 'cli',
        name: 'origin/x',
        head: '',
        upstream: '',
        worktree: '',
        subject: '',
        remote: true,
        ahead: 0,
        behind: 0,
        committed_at: '',
      },
    ]
    const roots = rootsFor('branches', { root, snapshot: data, branches })
    const [main, old] = roots[0]?.kids ?? []
    expect(roots[0]?.kids).toHaveLength(2)
    expect(main).toMatchObject({ worktree: 'cli', ref: undefined, readOnly: false, expandable: true })
    expect(old).toMatchObject({
      worktree: 'cli',
      ref: 'old',
      readOnly: true,
      expandable: true,
      detail: 'no worktree',
    })
  })
})

describe('moveKey', () => {
  const n = (key: string, expandable: boolean): ExNode => ({
    key,
    kind: expandable ? 'dir' : 'file',
    name: key,
    base: 'root',
    path: key,
    changed: 0,
    expandable,
  })
  const rows: Row[] = [
    { node: n('a', true), depth: 0, expanded: true },
    { node: n('a/b', true), depth: 1, expanded: false },
    { node: n('a/c', false), depth: 1, expanded: false },
    { node: n('z', true), depth: 0, expanded: false },
  ]
  it.each([
    ['ArrowDown from 0', 0, 'ArrowDown', { index: 1 }],
    ['ArrowDown at the end', 3, 'ArrowDown', { index: 3 }],
    ['ArrowUp at the top', 0, 'ArrowUp', { index: 0 }],
    ['ArrowUp', 2, 'ArrowUp', { index: 1 }],
    ['ArrowRight expands', 1, 'ArrowRight', { index: 1, action: 'expand' }],
    ['ArrowRight on open goes to the first child', 0, 'ArrowRight', { index: 1 }],
    ['ArrowRight on a file stays', 2, 'ArrowRight', { index: 2 }],
    ['ArrowLeft collapses', 0, 'ArrowLeft', { index: 0, action: 'collapse' }],
    ['ArrowLeft goes to the parent', 2, 'ArrowLeft', { index: 0 }],
    ['ArrowLeft at the top stays', 3, 'ArrowLeft', { index: 3 }],
    ['Enter opens', 2, 'Enter', { index: 2, action: 'open' }],
    ['Space previews', 2, ' ', { index: 2, action: 'preview' }],
    ['Home', 2, 'Home', { index: 0 }],
    ['End', 0, 'End', { index: 3 }],
    ['other key', 1, 'x', { index: 1 }],
  ])('%s', (_name, index, key, want) => {
    expect(moveKey(rows, index, key)).toEqual(want)
  })
})

describe('targetFor', () => {
  const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage
  const model = new ExplorerModel({} as ApiClient, createStore({ storage }))
  const file = (status: string): ExNode =>
    entryNode(entry('a.go', 'file', { status }), { base: 'root', worktree: 'w' })
  it('opens a changed file as a diff and another file as code', () => {
    expect(model.targetFor(file('M'))?.kind).toBe('diff')
    expect(model.targetFor(file(''))?.kind).toBe('code')
  })

  it('opens a file below a folder root with no worktree', () => {
    const n = entryNode(entry('config.toml'), { base: 'root' })
    expect(model.targetFor(n)).toEqual({ kind: 'code', worktree: '', path: 'config.toml' })
    expect(model.isSelected(n, { kind: 'code', worktree: '', path: 'config.toml' })).toBe(true)
  })
})

describe('plain root file', () => {
  it('opens from the explorer and reveals the row', async () => {
    const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage
    const store = createStore({ storage })
    store.root.value = root
    const model = new ExplorerModel({} as ApiClient, store)
    model.snapshot.value = { state: 'ready', value: snap() }
    model.rootTree.value = tree([entry('config.toml')])
    const row = model.rows.value[0]
    if (!row) throw new Error('no root file row')
    expect(row.node.worktree).toBeUndefined()
    await model.activate(row.node, false)
    expect(store.activeTab.value?.target).toEqual({ kind: 'code', worktree: '', path: 'config.toml' })
    expect(model.isSelected(row.node, store.activeTab.value?.target)).toBe(true)
    await model.reveal({ kind: 'code', worktree: '', path: 'config.toml' })
    expect(model.focused.value).toBe('root/config.toml')
  })
})
