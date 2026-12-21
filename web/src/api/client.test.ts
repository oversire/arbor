import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiClient, ApiError } from './client'

type Call = { url: string; init: RequestInit }

function fake(status: number, body: unknown) {
  const calls: Call[] = []
  const impl: typeof fetch = async (input, init) => {
    calls.push({ url: String(input), init: init ?? {} })
    return new Response(JSON.stringify(body), { status })
  }
  return { calls, client: new ApiClient({ token: 'tok', fetch: impl }) }
}

describe('ApiClient.call', () => {
  it('gives a list as repeated query keys', async () => {
    const { calls, client } = fake(200, {})
    await client.call('events watch', { worktree: ['a', 'b'] })
    expect(calls[0]?.url).toBe('/v1/events?worktree=a&worktree=b')
  })

  it('skips the keys that the input does not have', async () => {
    const { calls, client } = fake(200, {})
    await client.call('tree', { worktree: 'w', changed_only: true })
    expect(calls[0]?.url).toBe('/v1/tree?worktree=w&changed_only=true')
  })

  it('maps a 409 envelope to a conflict error', async () => {
    const { client } = fake(409, { error: { code: 'conflict', message: 'stale' } })
    const err = await client.call('ops').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ code: 'conflict', status: 409, message: 'stale' })
  })

  it('keeps the result of a 428 envelope', async () => {
    const { client } = fake(428, {
      error: { code: 'confirm_required', message: 'sure?' },
      result: { plan: 1 },
    })
    const err = await client.call('ops').catch((e: unknown) => e)
    expect(err).toMatchObject({ code: 'confirm_required', status: 428, result: { plan: 1 } })
  })

  it('maps a fetch rejection to an internal error', async () => {
    const client = new ApiClient({
      token: 't',
      fetch: async () => {
        throw new TypeError('offline')
      },
    })
    await expect(client.call('ops')).rejects.toMatchObject({ code: 'internal', message: 'offline' })
  })
})

describe('ApiClient.call on a POST', () => {
  it('sends JSON, the token, If-Match and confirm', async () => {
    const calls: Call[] = []
    const client = new ApiClient({
      token: 'tok',
      ops: [{ name: 'x write', method: 'POST', path: '/v1/x/write' }],
      fetch: async (input, init) => {
        calls.push({ url: String(input), init: init ?? {} })
        return new Response('{}')
      },
    })
    const post = client as unknown as { call(op: string, input: object, opts: object): Promise<unknown> }
    await post.call('x write', { path: 'a' }, { ifMatch: 'r1', confirm: true })
    const [call] = calls
    expect(call?.url).toBe('/v1/x/write')
    expect(call?.init.method).toBe('POST')
    expect(call?.init.body).toBe('{"path":"a","confirm":true}')
    expect(call?.init.headers).toEqual({
      'Content-Type': 'application/json',
      'X-Arbor-Token': 'tok',
      'If-Match': 'r1',
    })
  })
})

describe('ApiClient workspace', () => {
  it('sends X-Arbor-Workspace on a GET and a POST', async () => {
    const calls: Call[] = []
    const client = new ApiClient({
      token: 'tok',
      ops: [
        { name: 'ops', method: 'GET', path: '/v1/ops' },
        { name: 'x write', method: 'POST', path: '/v1/x/write' },
      ],
      fetch: async (input, init) => {
        calls.push({ url: String(input), init: init ?? {} })
        return new Response('{}')
      },
    })
    client.setWorkspace('/r')
    await client.call('ops')
    const post = client as unknown as { call(op: string, input: object, opts: object): Promise<unknown> }
    await post.call('x write', {}, {})
    const getHeaders = calls[0]?.init.headers as Record<string, string>
    const postHeaders = calls[1]?.init.headers as Record<string, string>
    expect(getHeaders['X-Arbor-Workspace']).toBe('/r')
    expect(postHeaders['X-Arbor-Workspace']).toBe('/r')
  })

  it('sends no workspace header with no workspace', async () => {
    const calls: Call[] = []
    const client = new ApiClient({
      token: 'tok',
      fetch: async (input, init) => {
        calls.push({ url: String(input), init: init ?? {} })
        return new Response('{}')
      },
    })
    await client.call('ops')
    expect(calls[0]?.init.headers).toBeUndefined()
  })

  it('adds workspace to the watch query', () => {
    const sources: FakeSource[] = []
    const client = new ApiClient({
      token: 't',
      eventSource: (url) => {
        const s = new FakeSource(url)
        sources.push(s)
        return s as unknown as EventSource
      },
    })
    client.setWorkspace('/r')
    const stop = client.watch(['a'], () => undefined)
    expect(sources[0]?.url).toBe('/v1/events?worktree=a&workspace=%2Fr')
    stop()
  })
})

class FakeSource {
  onopen: (() => void) | null = null
  onmessage: ((m: { data: string }) => void) | null = null
  onerror: (() => void) | null = null
  closed = false
  constructor(readonly url: string) {}
  close() {
    this.closed = true
  }
}

describe('ApiClient.watch', () => {
  afterEach(() => vi.useRealTimers())

  it('opens again with backoff and sends a resync', () => {
    vi.useFakeTimers()
    const sources: FakeSource[] = []
    const client = new ApiClient({
      token: 't',
      eventSource: (url) => {
        const s = new FakeSource(url)
        sources.push(s)
        return s as unknown as EventSource
      },
    })
    const seen: string[] = []
    const stop = client.watch(['a', 'b'], (ev) => seen.push(ev.kind))
    expect(sources[0]?.url).toBe('/v1/events?worktree=a&worktree=b')
    sources[0]?.onopen?.()
    sources[0]?.onmessage?.({ data: '{"kind":"hello","time":"t"}' })
    sources[0]?.onerror?.()
    expect(sources[0]?.closed).toBe(true)
    vi.advanceTimersByTime(1000)
    expect(sources).toHaveLength(2)
    sources[1]?.onerror?.()
    vi.advanceTimersByTime(1999)
    expect(sources).toHaveLength(2)
    vi.advanceTimersByTime(1)
    expect(sources).toHaveLength(3)
    sources[2]?.onopen?.()
    expect(seen).toEqual(['hello', 'resync'])
    stop()
    expect(sources[2]?.closed).toBe(true)
  })
})
