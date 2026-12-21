import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import { addChoices, shortPath, WorkspacesModel } from './workspaces'

type Call = { url: string; method: string; body: unknown }

function modelWith(responses: ((call: Call) => { status: number; body: unknown })[]) {
  const calls: Call[] = []
  const impl: typeof fetch = async (input, init) => {
    const call: Call = {
      url: String(input),
      method: init?.method ?? 'GET',
      body: init?.body ? JSON.parse(String(init.body)) : undefined,
    }
    calls.push(call)
    const next = responses.shift()
    const out = next ? next(call) : { status: 404, body: { error: { code: 'not_found', message: 'no' } } }
    return new Response(JSON.stringify(out.body), { status: out.status })
  }
  const api = new ApiClient({ token: 't', fetch: impl })
  return { model: new WorkspacesModel(api), calls }
}

describe('addChoices', () => {
  it('gives the folder and the parent of a file', () => {
    expect(addChoices('/ws/a/x.md', '/home/me')).toEqual(['/ws/a', '/ws'])
  })

  it('gives a folder and its parent', () => {
    expect(addChoices('/ws/a/notes', '/home/me')).toEqual(['/ws/a/notes', '/ws/a'])
  })

  it('gives a folder that ends with a slash and its parent', () => {
    expect(addChoices('/ws/a/notes/', '/home/me')).toEqual(['/ws/a/notes', '/ws/a'])
  })

  it('drops the root folder', () => {
    expect(addChoices('/x.md', '/home/me')).toEqual([])
  })

  it('drops the home folder', () => {
    expect(addChoices('/home/me/Downloads/x.md', '/home/me')).toEqual(['/home/me/Downloads'])
  })
})

describe('shortPath', () => {
  it('writes the home folder as a tilde', () => {
    expect(shortPath('/home/me/ws', '/home/me')).toBe('~/ws')
    expect(shortPath('/home/me', '/home/me')).toBe('~')
    expect(shortPath('/other/ws', '/home/me')).toBe('/other/ws')
  })

  it('keeps the path when there is no home', () => {
    expect(shortPath('/other/ws', '')).toBe('/other/ws')
  })
})

describe('WorkspacesModel', () => {
  it('sets the message for a forbidden add', async () => {
    const { model, calls } = modelWith([
      () => ({ status: 403, body: { error: { code: 'forbidden', message: 'no token' } } }),
    ])
    const ok = await model.add('/ws/a')
    expect(ok).toBe(false)
    expect(model.message.value).toBe('Arbor needs the token to add a folder. Open the page from arbor open.')
    expect(calls).toHaveLength(1)
  })

  it('loads the list again after a good add', async () => {
    const { model, calls } = modelWith([
      () => ({ status: 200, body: { root: '/ws/a', added: true, taken_in: [] } }),
      () => ({
        status: 200,
        body: {
          workspaces: [{ root: '/ws/a', repos: 1, worktrees: 2, worker: 'running', pages: 1 }],
        },
      }),
    ])
    const ok = await model.add('/ws/a')
    expect(ok).toBe(true)
    expect(calls.map((c) => c.url)).toEqual(['/v1/workspaces/add', '/v1/workspaces'])
    expect(calls[0]?.body).toEqual({ path: '/ws/a' })
    expect(model.list.value).toEqual({
      state: 'ready',
      value: [{ root: '/ws/a', repos: 1, worktrees: 2, worker: 'running', pages: 1 }],
    })
  })

  it('calls workspace rm with path and loads the list again', async () => {
    const { model, calls } = modelWith([
      () => ({ status: 200, body: { root: '/ws/a' } }),
      () => ({ status: 200, body: { workspaces: [] } }),
    ])
    const ok = await model.remove('/ws/a')
    expect(ok).toBe(true)
    expect(calls.map((c) => c.url)).toEqual(['/v1/workspaces/remove', '/v1/workspaces'])
    expect(calls[0]?.body).toEqual({ path: '/ws/a' })
    expect(model.list.value).toEqual({ state: 'ready', value: [] })
  })
})
