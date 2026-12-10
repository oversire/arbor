import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import type { Worktree } from '../api/types'
import { EditModel } from './edit'
import { createStore, type Target } from './store'

const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage

function wt(id: string, main: boolean): Worktree {
  return {
    id,
    repo: 'r',
    name: id,
    path: `/w/${id}`,
    branch: 'b',
    head: 'h',
    group: '',
    nested_in: '',
    lock_reason: '',
    main,
    detached: false,
    locked: false,
    prunable: false,
    gone: false,
    inside: true,
  }
}

type Seen = { url: string; method: string; ifMatch: string | null; body: unknown }

type Reply = { status: number; body: unknown }

// A fake server. A POST gets the next reply of `writes`. A GET of file gives `disk`.
function setup(
  writes: Reply[],
  disk = { text: 'theirs\n', revision: 'sha256:t' },
  settings = { edit_main: false },
) {
  const seen: Seen[] = []
  const queue = [...writes]
  const impl: typeof fetch = async (input, init) => {
    const url = String(input)
    const method = init?.method ?? 'GET'
    seen.push({
      url,
      method,
      ifMatch: new Headers(init?.headers).get('If-Match'),
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    })
    if (url.startsWith('/v1/config'))
      return new Response(JSON.stringify({ ...settings, file: '' }), { status: 200 })
    if (method === 'GET')
      return new Response(JSON.stringify({ ...disk, worktree: 'w', path: 'a.go' }), { status: 200 })
    const r = queue.shift() ?? { status: 200, body: {} }
    return new Response(JSON.stringify(r.body), { status: r.status })
  }
  const api = new ApiClient({ token: 't', fetch: impl })
  const store = createStore({ storage })
  const wts = [wt('w', false), wt('m', true)]
  const confirms: string[] = []
  const answer = { value: true }
  const edit = new EditModel({
    api,
    store,
    worktree: (id) => wts.find((w) => w.id === id),
    confirm: (t) => {
      confirms.push(t)
      return answer.value
    },
  })
  const open = (target: Partial<Target> = {}) => {
    store.open({ kind: 'code', worktree: 'w', path: 'a.go', ...target })
    const tab = store.activeTab.value
    if (!tab) throw new Error('no tab')
    return tab
  }
  return { edit, store, seen, open, confirms, answer }
}

describe('EditModel start', () => {
  it('refuses a main checkout and a ref, and allows a worktree', () => {
    const e = setup([])
    expect(e.edit.startEdit(e.open({ worktree: 'm' }), { text: 'a', revision: 'r' })).toBe(false)
    expect(e.edit.startEdit(e.open({ ref: 'main' }), { text: 'a', revision: 'r' })).toBe(false)
    expect(e.edit.canEdit(e.open({ worktree: 'm' }))).toEqual({
      ok: false,
      reason: 'read-only · main checkout',
    })
    expect(e.edit.startEdit(e.open(), { text: 'a', revision: 'r' })).toBe(true)
    expect(e.edit.edits.value.size).toBe(1)
  })

  it('allows a main checkout when config.json says so', async () => {
    const e = setup([], undefined, { edit_main: true })
    await e.edit.loadSettings()
    expect(e.edit.startEdit(e.open({ worktree: 'm' }), { text: 'a', revision: 'r' })).toBe(true)
  })
})

describe('EditModel changed', () => {
  it('sets dirty only when the text differs from the original', () => {
    const e = setup([])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'r' })
    e.edit.changed(tab.id, 'ab')
    expect(e.edit.anyDirty.value).toBe(true)
    e.edit.changed(tab.id, 'a')
    expect(e.edit.anyDirty.value).toBe(false)
  })
})

describe('EditModel save', () => {
  it('writes with the revision and keeps the new revision', async () => {
    const e = setup([{ status: 200, body: { revision: 'sha256:new', bytes: 2 } }])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'sha256:old' })
    e.edit.changed(tab.id, 'ab')
    expect(await e.edit.save(tab, 'ab')).toBe(true)
    const s = e.edit.session(tab.id)
    expect(s).toMatchObject({ revision: 'sha256:new', original: 'ab', dirty: false, status: 'editing' })
    const post = e.seen.find((x) => x.method === 'POST')
    expect(post?.ifMatch).toBe('sha256:old')
    expect(post?.body).toEqual({ worktree: 'w', path: 'a.go', if_match: 'sha256:old', content: 'ab' })
    expect(e.edit.anyDirty.value).toBe(false)
  })

  it('reads the file on a 409 and shows both versions', async () => {
    const e = setup([{ status: 409, body: { error: { code: 'conflict', message: 'The file changed.' } } }])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'sha256:old' })
    e.edit.changed(tab.id, 'mine')
    expect(await e.edit.save(tab, 'mine')).toBe(false)
    expect(e.edit.session(tab.id)).toMatchObject({
      status: 'conflict',
      dirty: true,
      theirs: { text: 'theirs\n', revision: 'sha256:t' },
    })
  })

  it('keepMine writes with the revision of the file on disk', async () => {
    const e = setup([
      { status: 409, body: { error: { code: 'conflict', message: 'x' } } },
      { status: 200, body: { revision: 'sha256:mine' } },
    ])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'sha256:old' })
    await e.edit.save(tab, 'mine')
    expect(await e.edit.keepMine(tab, 'mine')).toBe(true)
    const posts = e.seen.filter((x) => x.method === 'POST')
    expect(posts[1]?.ifMatch).toBe('sha256:t')
    expect(e.edit.session(tab.id)).toMatchObject({ status: 'editing', dirty: false, revision: 'sha256:mine' })
  })

  it('takeTheirs gives the disk text and ends the edit', async () => {
    const e = setup([{ status: 409, body: { error: { code: 'conflict', message: 'x' } } }])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'sha256:old' })
    await e.edit.save(tab, 'mine')
    expect(e.edit.takeTheirs(tab.id)).toEqual({ text: 'theirs\n', revision: 'sha256:t' })
    expect(e.edit.session(tab.id)).toBeUndefined()
  })

  it('keeps the edit on another error', async () => {
    const e = setup([{ status: 400, body: { error: { code: 'validation', message: 'bad path' } } }])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'r' })
    expect(await e.edit.save(tab, 'b')).toBe(false)
    expect(e.edit.session(tab.id)).toMatchObject({ status: 'error', message: 'bad path' })
  })
})

describe('EditModel cancel and close', () => {
  it('asks before it drops text that is not saved', () => {
    const e = setup([])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'r' })
    e.edit.changed(tab.id, 'b')
    e.answer.value = false
    expect(e.edit.cancel(tab.id)).toBe(false)
    expect(e.edit.session(tab.id)).toBeDefined()
    e.store.close(tab.id)
    expect(e.store.tabs.value).toHaveLength(1)
    e.answer.value = true
    e.store.close(tab.id)
    expect(e.store.tabs.value).toHaveLength(0)
    expect(e.edit.session(tab.id)).toBeUndefined()
    expect(e.confirms).toHaveLength(3)
  })

  it('does not ask when nothing changed', () => {
    const e = setup([])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'r' })
    expect(e.edit.cancel(tab.id)).toBe(true)
    expect(e.confirms).toHaveLength(0)
  })
})

describe('EditModel disk', () => {
  it('flags a file that changed on disk, and not the own revision', () => {
    const e = setup([])
    const tab = e.open()
    e.edit.startEdit(tab, { text: 'a', revision: 'r1' })
    e.edit.disk(tab.id, 'r1')
    expect(e.edit.session(tab.id)?.diskChanged).toBeFalsy()
    e.edit.disk(tab.id, 'r2')
    expect(e.edit.session(tab.id)?.diskChanged).toBe(true)
  })
})
