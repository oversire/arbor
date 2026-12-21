import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import type { CommitShow, Diff } from '../api/types'
import { diffTarget, pickFile, type RangeFile, RangeModel } from './range'
import { createStore, type Target } from './store'

const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage

function file(path: string): RangeFile {
  return {
    path,
    old_path: '',
    status: 'modified',
    additions: 1,
    deletions: 0,
    binary: false,
    generated: false,
  }
}

const commit: CommitShow = {
  worktree: 'w',
  sha: 'abcdef1234567890',
  parents: ['1234567890abcdef'],
  author: 'Test',
  author_email: 'test@example.com',
  authored_at: '2024-01-01T00:00:00Z',
  committer: 'Test',
  committed_at: '2024-01-01T00:00:00Z',
  subject: 'add b',
  body: '',
  refs: ['main'],
  files: [
    {
      path: 'b.txt',
      old_path: '',
      status: 'added',
      old_mode: '',
      new_mode: '100644',
      binary: false,
      generated: false,
      truncated: false,
      additions: 1,
      deletions: 0,
      hunks: [],
    },
  ],
  stats: { files: 1, additions: 1, deletions: 0 },
}

const diff: Diff = {
  worktree: 'w',
  ref: 'feat',
  mode: 'all',
  from: '111',
  to: '222',
  base: { ref: 'main', commit: '111', merge_base: '111' },
  head: '222',
  files: commit.files,
  stats: commit.stats,
  commits: [{ sha: '2222222', subject: 'feat one', author: 'Test', time: '2024-01-01T00:00:00Z' }],
}

describe('pickFile', () => {
  const files = [file('a.go'), file('dir/b.go'), file('dir/c.go')]

  it('gives the file of the exact path', () => {
    expect(pickFile(files, 'dir/b.go')?.path).toBe('dir/b.go')
  })

  it('gives the first file under a folder path', () => {
    expect(pickFile(files, 'dir')?.path).toBe('dir/b.go')
  })

  it('gives the first file for a missing path', () => {
    expect(pickFile(files, 'nope')?.path).toBe('a.go')
  })

  it('gives undefined for an empty list', () => {
    expect(pickFile([], 'a.go')).toBeUndefined()
  })
})

describe('diffTarget', () => {
  it('makes the commit diff spec and copies the line and side', () => {
    const t: Target = { kind: 'commit', worktree: 'w', ref: 'abc', path: 'a.go', line: 3, side: 'old' }
    expect(diffTarget(t, file('b.go'))).toEqual({
      kind: 'diff',
      worktree: 'w',
      path: 'b.go',
      diff: { mode: 'commit', commit: 'abc', layout: 'unified' },
      line: 3,
      side: 'old',
    })
  })

  it('makes the compare diff spec with ref and base', () => {
    const t: Target = {
      kind: 'compare',
      worktree: 'w',
      ref: 'feat',
      path: '',
      diff: { mode: 'all', base: 'main', layout: 'split' },
    }
    expect(diffTarget(t, file('b.go'))).toEqual({
      kind: 'diff',
      worktree: 'w',
      path: 'b.go',
      ref: 'feat',
      diff: { mode: 'all', base: 'main', layout: 'split' },
    })
  })
})

describe('RangeModel', () => {
  it('loads a commit with commit show', async () => {
    const calls: string[] = []
    const impl: typeof fetch = async (input) => {
      calls.push(String(input))
      return new Response(JSON.stringify(commit), { status: 200 })
    }
    const api = new ApiClient({ token: 't', fetch: impl })
    const model = new RangeModel(api, createStore({ storage }))
    await model.load({ kind: 'commit', worktree: 'w', path: 'b.txt', ref: 'abc' })
    expect(calls[0]?.startsWith('/v1/commit?')).toBe(true)
    expect(calls[0]).toContain('worktree=w')
    expect(calls[0]).toContain('rev=abc')
    expect(model.head.value).toEqual({
      state: 'ready',
      value: {
        kind: 'commit',
        commit: {
          sha: commit.sha,
          parents: commit.parents,
          author: commit.author,
          author_email: commit.author_email,
          authored_at: commit.authored_at,
          committer: commit.committer,
          committed_at: commit.committed_at,
          subject: commit.subject,
          body: commit.body,
          refs: commit.refs,
        },
      },
    })
    expect(model.files.value.map((f) => f.path)).toEqual(['b.txt'])
  })

  it('loads a compare with diff, ref and base', async () => {
    const calls: string[] = []
    const impl: typeof fetch = async (input) => {
      calls.push(String(input))
      return new Response(JSON.stringify(diff), { status: 200 })
    }
    const api = new ApiClient({ token: 't', fetch: impl })
    const model = new RangeModel(api, createStore({ storage }))
    await model.load({
      kind: 'compare',
      worktree: 'w',
      path: '',
      ref: 'feat',
      diff: { mode: 'all', base: 'main', layout: 'unified' },
    })
    expect(calls[0]?.startsWith('/v1/diff?')).toBe(true)
    expect(calls[0]).toContain('stat=true')
    expect(calls[0]).toContain('mode=all')
    expect(calls[0]).toContain('base=main')
    expect(calls[0]).toContain('ref=feat')
    expect(model.head.value).toEqual({
      state: 'ready',
      value: { kind: 'compare', base: diff.base, head: 'feat', commits: diff.commits },
    })
    expect(model.files.value.map((f) => f.path)).toEqual(['b.txt'])
  })

  it('select retargets the tab and keeps its id', () => {
    const store = createStore({ storage })
    store.open({ kind: 'commit', worktree: 'w', path: 'a.go', ref: 'abc' })
    const id = store.active.value
    const model = new RangeModel({} as unknown as ApiClient, store)
    model.select('dir/b.go')
    expect(store.tabs.value).toHaveLength(1)
    expect(store.tabs.value[0]?.id).toBe(id)
    expect(store.tabs.value[0]?.target.path).toBe('dir/b.go')
  })
})
