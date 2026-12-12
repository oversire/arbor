import { signal } from '@preact/signals'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClient } from '../../api/client'
import type { Status, Worktree } from '../../api/types'
import type { ScanReport } from '../../codemap/types'
import { createStore } from '../../state/store'
import { SCAN_DELAY_MS, ScanModel } from './scanModel'

const fixtures = import.meta.glob('../../../../codemap/testdata/fixtures/scan/*.json', {
  eager: true,
  import: 'default',
})
const report = (name: string) => {
  const hit = Object.entries(fixtures).find(([f]) => f.endsWith(name))
  if (!hit) throw new Error(`no fixture ${name}`)
  return structuredClone(hit[1]) as ScanReport
}

const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage

type Seen = { method: string; path: string; query: URLSearchParams; body: unknown }

const WORKTREES: Record<string, Partial<Worktree>> = {
  repo: { id: 'repo', name: 'repo', main: true, status: { base: { ref: 'main' } } as Status },
  feature: {
    id: 'feature',
    name: 'feature',
    main: false,
    status: { base: { ref: 'main' } } as Status,
  },
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

// The fake answer of the scan ops.
function answer(url: URL, body: { id?: string[] } | undefined, failAccept: boolean): Response {
  const q = url.searchParams
  switch (url.pathname) {
    case '/v1/scan': {
      const out: Record<string, unknown> = {
        ...report(q.has('base') ? 'diff.json' : 'baseline.json'),
        worktree: q.get('worktree') ?? '',
        failed: false,
      }
      if (q.get('format') === 'md') out.markdown = '### arbor scan'
      return json(out)
    }
    case '/v1/scan/accept':
      if (failAccept) return json({ error: { code: 'not_found', message: 'no such finding' } }, 404)
      return json({ accepted: (body?.id ?? []).map((id) => ({ id })) })
    case '/v1/scan/reopen':
      return json({ reopened: body?.id ?? [] })
  }
  return json({})
}

function setup(o: { failAccept?: boolean } = {}) {
  const seen: Seen[] = []
  const impl: typeof fetch = async (input, init) => {
    const url = new URL(String(input), 'http://x')
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    seen.push({ method: init?.method ?? 'GET', path: url.pathname, query: url.searchParams, body })
    return answer(url, body, o.failAccept ?? false)
  }
  const api = new ApiClient({ token: 't', fetch: impl })
  const store = createStore({ storage })
  const map = {
    focusWorktree: signal<string | undefined>(undefined),
    loads: signal(0),
    findingsHint: signal(0),
  }
  const explorer = { worktree: (id: string) => WORKTREES[id] as Worktree | undefined }
  let t = 0
  const scan = new ScanModel(api, store, map, explorer, { now: () => (t += 250) })
  const stop = scan.start()
  const scans = () => seen.filter((s) => s.path === '/v1/scan')
  const flush = () => vi.advanceTimersByTimeAsync(SCAN_DELAY_MS + 50)
  return { scan, map, store, seen, scans, stop, flush }
}

let env: ReturnType<typeof setup>

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  env.stop()
  env.store.dispose()
  vi.useRealTimers()
})

describe('ScanModel', () => {
  it('scans a feature worktree against its base and the main checkout as baseline', async () => {
    env = setup()
    env.map.focusWorktree.value = 'feature'
    await env.flush()
    expect(env.scans()[0]?.query.get('base')).toBe('main')
    expect(env.scan.focus.value.state).toBe('ready')
    expect(env.scan.title('feature')).toBe('Scan · feature vs main')
    env.map.focusWorktree.value = 'repo'
    await env.flush()
    const last = env.scans().at(-1)
    expect(last?.query.get('worktree')).toBe('repo')
    expect(last?.query.has('base')).toBe(false)
    expect(env.scan.title('repo')).toBe('Scan · repo')
  })

  it('maps the findings by symbol', async () => {
    env = setup()
    env.map.focusWorktree.value = 'feature'
    await env.flush()
    const want = report('diff.json')
    const by = env.scan.byRow.value
    for (const f of want.findings) expect(by.get(f.symbol)?.map((x) => x.id)).toContain(f.id)
    expect(env.scan.openCount.value).toBe(want.summary.high + want.summary.medium + want.summary.low)
    const view = env.scan.focus.value
    expect(view.state === 'ready' && view.value.tookMs).toBe(250)
  })

  it('loads again on a findings hint and not on a marks toggle', async () => {
    env = setup()
    env.map.focusWorktree.value = 'feature'
    await env.flush()
    expect(env.scans()).toHaveLength(1)
    env.map.findingsHint.value++
    await env.flush()
    expect(env.scans()).toHaveLength(2)
    env.map.loads.value++
    await env.flush()
    expect(env.scans()).toHaveLength(3)
    await env.flush()
    expect(env.scans()).toHaveLength(3)
  })

  it('loads with accepted when showAccepted is on', async () => {
    env = setup()
    env.map.focusWorktree.value = 'feature'
    await env.flush()
    env.scan.showAccepted.value = true
    await env.flush()
    expect(env.scans().at(-1)?.query.get('accepted')).toBe('true')
  })

  it('accepts with the base and the ids, then loads again', async () => {
    env = setup()
    env.map.focusWorktree.value = 'feature'
    await env.flush()
    const ok = await env.scan.accept('feature', ['a', 'b'], 'small list')
    expect(ok).toBe(true)
    const post = env.seen.find((s) => s.path === '/v1/scan/accept')
    expect(post?.body).toEqual({ worktree: 'feature', id: ['a', 'b'], base: 'main', note: 'small list' })
    expect(env.store.message.value).toBe('Accepted 2 findings.')
    await env.flush()
    expect(env.scans()).toHaveLength(2)
  })

  it('reopens', async () => {
    env = setup()
    env.map.focusWorktree.value = 'repo'
    await env.flush()
    expect(await env.scan.reopen('repo', ['a'])).toBe(true)
    const post = env.seen.find((s) => s.path === '/v1/scan/reopen')
    expect(post?.body).toEqual({ worktree: 'repo', id: ['a'] })
    expect(env.store.message.value).toBe('Opened 1 finding again.')
    await env.flush()
    expect(env.scans()).toHaveLength(2)
  })

  it('gives the markdown of format md', async () => {
    env = setup()
    expect(await env.scan.markdown('feature')).toBe('### arbor scan')
    const q = env.scans().at(-1)?.query
    expect(q?.get('format')).toBe('md')
    expect(q?.get('base')).toBe('main')
  })

  it('loads the report of an open Scan tab of another worktree', async () => {
    env = setup()
    env.map.focusWorktree.value = 'repo'
    env.scan.open('feature')
    await env.flush()
    expect(env.store.activeTab.value?.target).toEqual({ kind: 'scan', worktree: 'feature', path: 'scan' })
    expect(
      env
        .scans()
        .map((s) => s.query.get('worktree'))
        .sort(),
    ).toEqual(['feature', 'repo'])
    expect(env.scan.reportFor('feature').state).toBe('ready')
    expect(env.scan.reports.value.size).toBe(2)
  })

  it('writes the error of a failed accept to the message', async () => {
    env = setup({ failAccept: true })
    expect(await env.scan.accept('feature', ['x'])).toBe(false)
    expect(env.store.message.value).toBe('no such finding')
  })
})
