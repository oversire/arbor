import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import type { Note, NoteBook } from '../api/types'
import { createStore } from '../state/store'
import { canNote, NotesModel, type NoteView, notesForSide, rangeFromDrag } from './notes'

const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage

function note(over: Partial<Note>): Note {
  return {
    id: 'n_1',
    kind: 'should',
    text: 'text',
    target: 'line',
    path: 'a.go',
    side: 'new',
    line: 1,
    end_line: 1,
    code: '',
    hash: 'h',
    symbol: '',
    commit: 'c',
    created_at: '',
    updated_at: '',
    current_line: 1,
    current_end_line: 1,
    outdated: false,
    ...over,
  }
}

function book(worktree: string, revision: string, notes: Note[]): NoteBook {
  return { worktree, worktree_path: `/w/${worktree}`, branch: 'b', revision, round: 1, notes }
}

type Seen = { method: string; url: string; ifMatch: string | null; body: unknown }

// A fake server: GET note ls gives the book of the worktree, a POST gives `reply`.
function setup(
  books: Record<string, NoteBook>,
  reply: { status: number; body: unknown } = { status: 200, body: {} },
) {
  const seen: Seen[] = []
  const impl: typeof fetch = async (input, init) => {
    const url = String(input)
    const headers = new Headers(init?.headers)
    seen.push({
      method: init?.method ?? 'GET',
      url,
      ifMatch: headers.get('If-Match'),
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    })
    if (url.startsWith('/v1/notes?')) {
      const id = new URL(url, 'http://x').searchParams.get('worktree') ?? ''
      return new Response(JSON.stringify(books[id]), { status: 200 })
    }
    return new Response(JSON.stringify(reply.body), { status: reply.status })
  }
  const store = createStore({ storage })
  store.open({ kind: 'code', worktree: 'a', path: 'a.go' })
  const explorer = { groupOf: (id: string) => (id === 'a' || id === 'b' ? ['a', 'b'] : [id]) }
  const model = new NotesModel(new ApiClient({ token: 't', fetch: impl }), store, explorer)
  return { model, store, seen }
}

describe('NotesModel', () => {
  it('sends If-Match with the revision of the book', async () => {
    const { model, seen } = setup(
      { a: book('a', '3', []) },
      { status: 200, body: { revision: '4', note: {} } },
    )
    await model.load('a')
    await model.add('a', { kind: 'must', text: 'fix', path: 'a.go', side: 'new', line: 2, endLine: 3 })
    const post = seen.find((s) => s.method === 'POST')
    expect(post?.url).toBe('/v1/notes/add')
    expect(post?.ifMatch).toBe('3')
    expect(post?.body).toMatchObject({
      worktree: 'a',
      text: 'fix',
      kind: 'must',
      target: 'line',
      line: 2,
      end_line: 3,
    })
  })

  it('keeps the typed text when the bridge gets a composer as the range', async () => {
    const { model, seen } = setup(
      { a: book('a', '3', []) },
      { status: 200, body: { revision: '4', note: {} } },
    )
    await model.load('a')
    const bridge = model.bridgeFor({ target: { worktree: 'a', path: 'a.go' }, mode: 'code', side: 'new' })
    const composer = {
      worktree: 'a',
      path: 'a.go',
      side: 'new' as const,
      line: 2,
      endLine: 2,
      kind: 'should' as const,
      text: '',
    }
    await bridge?.add(composer, 'must', 'typed')
    const post = seen.find((s) => s.method === 'POST')
    expect(post?.body).toMatchObject({ text: 'typed', kind: 'must' })
  })

  it('loads again and tells the user after a conflict', async () => {
    const { model, store, seen } = setup(
      { a: book('a', '3', []) },
      { status: 409, body: { error: { code: 'conflict', message: 'stale' } } },
    )
    await model.load('a')
    const loads = seen.length
    await model.remove('a', 'n_1')
    expect(store.message.value).toBe('The notes changed. Try again.')
    expect(seen.length).toBe(loads + 2)
    expect(seen.at(-1)?.url).toContain('/v1/notes?worktree=a')
  })

  it('joins the books of a group and sorts each by path and line', async () => {
    const { model } = setup({
      a: book('a', '1', [
        note({ id: 'n_a3', path: 'z.go', current_line: 1 }),
        note({ id: 'n_a2', path: 'a.go', current_line: 9 }),
        note({ id: 'n_a1', path: 'a.go', current_line: 2 }),
      ]),
      b: book('b', '1', [note({ id: 'n_b1', path: 'b.go', current_line: 5 })]),
    })
    await Promise.all([model.load('a'), model.load('b')])
    expect(model.current.value.map((n) => n.id)).toEqual(['n_a1', 'n_a2', 'n_a3'])
    model.scope.value = 'group'
    expect(model.ids.value).toEqual(['a', 'b'])
    expect(model.current.value.map((n) => `${n.worktree}:${n.id}`)).toEqual([
      'a:n_a1',
      'a:n_a2',
      'a:n_a3',
      'b:n_b1',
    ])
    expect(model.count.value).toBe(4)
  })

  it('loads a worktree again on notes.changed', async () => {
    const { model, seen } = setup({ a: book('a', '1', []), b: book('b', '1', []) })
    await model.onEvent({ kind: 'notes.changed', worktree: 'a', time: '' })
    expect(seen.map((s) => s.url)).toEqual(['/v1/notes?worktree=a'])
    await model.onEvent({ kind: 'notes.changed', worktree: 'other', time: '' })
    await model.onEvent({ kind: 'worktree.changed', worktree: 'a', time: '' })
    expect(seen).toHaveLength(1)
    await model.onEvent({ kind: 'resync', time: '' })
    expect(seen).toHaveLength(2)
  })

  it('adds one symbol note for each finding, in order', async () => {
    const { model, seen } = setup(
      { a: book('a', '3', []) },
      { status: 200, body: { revision: '4', note: {} } },
    )
    await model.load('a')
    const n = await model.addSymbolNotes('a', [
      {
        path: 'a.go',
        line: 4,
        symbol: 'pkg#A',
        kind: 'question',
        text: 'High risk, sql-in-loop: x Check: y',
      },
      { path: 'b.go', line: 9, symbol: 'pkg#B', kind: 'nit', text: 'Low risk, cpu-in-loop: x Check: y' },
    ])
    expect(n).toBe(2)
    const posts = seen.filter((s) => s.method === 'POST')
    expect(posts.map((p) => p.url)).toEqual(['/v1/notes/add', '/v1/notes/add'])
    expect(posts.map((p) => p.body)).toEqual([
      {
        worktree: 'a',
        text: 'High risk, sql-in-loop: x Check: y',
        kind: 'question',
        target: 'symbol',
        symbol: 'pkg#A',
        path: 'a.go',
        line: 4,
        end_line: 4,
      },
      {
        worktree: 'a',
        text: 'Low risk, cpu-in-loop: x Check: y',
        kind: 'nit',
        target: 'symbol',
        symbol: 'pkg#B',
        path: 'b.go',
        line: 9,
        end_line: 9,
      },
    ])
  })

  it('stops the symbol notes at the first failed write', async () => {
    const { model, store, seen } = setup(
      { a: book('a', '3', []) },
      { status: 400, body: { error: { code: 'validation', message: 'bad note' } } },
    )
    const n = await model.addSymbolNotes('a', [
      { path: 'a.go', line: 4, symbol: 'pkg#A', kind: 'question', text: 'x' },
      { path: 'b.go', line: 9, symbol: 'pkg#B', kind: 'nit', text: 'y' },
    ])
    expect(n).toBe(0)
    expect(seen.filter((s) => s.method === 'POST')).toHaveLength(1)
    expect(store.message.value).toBe('bad note')
  })

  it('opens the file of a note at its current line', async () => {
    const { model, store } = setup({})
    model.open({ ...note({ path: 'x/y.go', current_line: 7 }), worktree: 'a' })
    expect(store.activeTab.value?.target).toMatchObject({ path: 'x/y.go', line: 7, worktree: 'a' })
  })

  it('does not load or take notes for a file below the root folder', () => {
    const { model, store } = setup({})
    store.open({ kind: 'code', worktree: '', path: 'config.toml' })
    expect(model.worktree.value).toBeUndefined()
    expect(model.ids.value).toEqual([])
    expect(
      model.bridgeFor({ target: { worktree: '', path: 'config.toml' }, mode: 'code', side: 'new' }),
    ).toBeNull()
    model.composeAtCursor()
    expect(model.composer.value).toBeUndefined()
    expect(store.message.value).toBe('This view cannot take notes. Open the file on disk.')
  })

  it('gives a bridge only to an editor that shows the disk text', () => {
    const { model } = setup({})
    const target = { worktree: 'a', path: 'a.go' }
    expect(model.bridgeFor({ target, mode: 'code', side: 'new' })).not.toBeNull()
    expect(model.bridgeFor({ target: { ...target, ref: 'HEAD' }, mode: 'code', side: 'new' })).toBeNull()
    expect(model.bridgeFor({ target, mode: 'code', side: 'old' })).toBeNull()
  })
})

describe('rangeFromDrag', () => {
  it('orders the two lines', () => {
    expect(rangeFromDrag(9, 4)).toEqual({ line: 4, endLine: 9 })
    expect(rangeFromDrag(3, 3)).toEqual({ line: 3, endLine: 3 })
  })
})

describe('notesForSide', () => {
  const view = (over: Partial<Note>): NoteView => ({ ...note(over), worktree: 'a' })
  it('drops outdated notes, the other side, other files and file notes', () => {
    const list = [
      view({ id: 'ok' }),
      view({ id: 'outdated', outdated: true, current_line: 0 }),
      view({ id: 'old', side: 'old' }),
      view({ id: 'other', path: 'b.go' }),
      view({ id: 'file', target: 'file', line: 0, current_line: 0 }),
    ]
    expect(notesForSide(list, 'a.go', 'new').map((n) => n.id)).toEqual(['ok'])
    expect(notesForSide(list, 'a.go', 'old').map((n) => n.id)).toEqual(['old'])
  })
})

describe('canNote', () => {
  it('needs the text of the disk, or of the merge base', () => {
    expect(canNote({}, 'code', 'new')).toBe(true)
    expect(canNote({ ref: 'HEAD' }, 'code', 'new')).toBe(false)
    expect(canNote({}, 'diff', 'new')).toBe(true)
    expect(canNote({ diff: { mode: 'commit', layout: 'unified' } }, 'diff', 'new')).toBe(false)
    expect(canNote({}, 'diff', 'old')).toBe(false)
    expect(canNote({ diff: { mode: 'all', layout: 'split' } }, 'diff', 'old')).toBe(true)
  })

  it('opens the file and the note form at a line', () => {
    const { model, store } = setup({ a: book('a', '3', []) })
    model.composeAt('a', { path: 'b.go', line: 7 })
    expect(store.activeTab.value?.target).toMatchObject({
      kind: 'code',
      worktree: 'a',
      path: 'b.go',
      line: 7,
    })
    expect(model.composer.value).toEqual({
      worktree: 'a',
      path: 'b.go',
      side: 'new',
      line: 7,
      endLine: 7,
      kind: 'should',
      text: '',
    })
    model.composeAt('a', { path: 'b.go', line: 9, kind: 'must', text: 'check the loop' })
    expect(model.composer.value).toMatchObject({ line: 9, kind: 'must', text: 'check the loop' })
  })
})
