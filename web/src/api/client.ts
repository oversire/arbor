import { OPS, type OpInputs, type OpName } from './ops.gen'
import type { ArborEvent, OpOutput } from './types'

export type ErrorCode =
  | 'not_found'
  | 'conflict'
  | 'validation'
  | 'confirm_required'
  | 'forbidden'
  | 'internal'

const CODES: readonly string[] = [
  'not_found',
  'conflict',
  'validation',
  'confirm_required',
  'forbidden',
  'internal',
]

export class ApiError extends Error {
  readonly code: ErrorCode
  readonly status: number
  readonly result?: unknown

  constructor(code: ErrorCode, message: string, status: number, result?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.code = code
    this.status = status
    if (result !== undefined) this.result = result
  }
}

export type CallOptions = { ifMatch?: string; confirm?: boolean; signal?: AbortSignal }

type OpSpec = { readonly name: string; readonly method: string; readonly path: string }

type ClientOptions = {
  token: string
  base?: string
  ops?: readonly OpSpec[]
  fetch?: typeof fetch
  eventSource?: (url: string) => EventSource
  workspace?: string
}

const RETRY_FIRST = 1000
const RETRY_MAX = 30000

export class ApiClient {
  private readonly token: string
  private readonly base: string
  private readonly ops: readonly OpSpec[]
  private readonly doFetch: typeof fetch
  private readonly makeSource: (url: string) => EventSource
  private workspace: string | undefined

  constructor(opts: ClientOptions) {
    this.token = opts.token
    this.base = opts.base ?? ''
    this.ops = opts.ops ?? OPS
    this.doFetch = opts.fetch ?? ((input, init) => fetch(input, init))
    this.makeSource = opts.eventSource ?? ((url) => new EventSource(url))
    this.workspace = opts.workspace
  }

  // Names the workspace of each later call. The event stream gets it in the query.
  setWorkspace(root: string | undefined): void {
    this.workspace = root
  }

  async call<N extends OpName>(op: N, input?: OpInputs[N], opts: CallOptions = {}): Promise<OpOutput<N>> {
    const spec = this.ops.find((o) => o.name === op)
    if (!spec) throw new ApiError('internal', `unknown op ${op}`, 0)
    const { url, init } = this.request(spec, (input ?? {}) as Record<string, unknown>, opts)
    let res: Response
    try {
      res = await this.doFetch(url, init)
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') throw err
      throw new ApiError('internal', err instanceof Error ? err.message : 'network failure', 0)
    }
    return (await this.read(res)) as OpOutput<N>
  }

  private request(
    spec: OpSpec,
    values: Record<string, unknown>,
    opts: CallOptions,
  ): { url: string; init: RequestInit } {
    const init: RequestInit = { method: spec.method }
    if (opts.signal) init.signal = opts.signal
    const workspace = this.workspace !== undefined ? { 'X-Arbor-Workspace': this.workspace } : {}
    if (spec.method === 'GET') {
      const q = query(values)
      if (this.workspace !== undefined) init.headers = workspace
      return { url: this.base + spec.path + (q ? `?${q}` : ''), init }
    }
    const headers: Record<string, string> = {
      ...workspace,
      'Content-Type': 'application/json',
      'X-Arbor-Token': this.token,
    }
    if (opts.ifMatch !== undefined) headers['If-Match'] = opts.ifMatch
    init.headers = headers
    init.body = JSON.stringify(opts.confirm ? { ...values, confirm: true } : values)
    return { url: this.base + spec.path, init }
  }

  private async read(res: Response): Promise<unknown> {
    let body: unknown
    try {
      body = await res.json()
    } catch {
      if (res.ok) throw new ApiError('internal', 'the answer is not JSON', res.status)
    }
    if (res.ok) return body
    const env = (body ?? {}) as { error?: { code?: string; message?: string }; result?: unknown }
    const code = CODES.includes(env.error?.code ?? '') ? (env.error?.code as ErrorCode) : 'internal'
    throw new ApiError(code, env.error?.message ?? `HTTP ${res.status}`, res.status, env.result)
  }

  // Opens the event stream. It opens again with backoff and sends a resync after a new open.
  watch(worktrees: string[], on: (ev: ArborEvent) => void): () => void {
    const path = this.ops.find((o) => o.name === 'events watch')?.path ?? '/v1/events'
    const q = query({ worktree: worktrees, workspace: this.workspace })
    const url = this.base + path + (q ? `?${q}` : '')
    let source: EventSource | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    let delay = RETRY_FIRST
    let opened = false
    let closed = false

    const connect = () => {
      const es = this.makeSource(url)
      source = es
      es.onopen = () => {
        delay = RETRY_FIRST
        if (opened) on({ kind: 'resync', time: new Date().toISOString() })
        opened = true
      }
      es.onmessage = (m) => {
        try {
          on(JSON.parse(String(m.data)) as ArborEvent)
        } catch {
          // A bad frame is not a change hint. Skip it.
        }
      }
      es.onerror = () => {
        es.close()
        if (closed) return
        timer = setTimeout(connect, delay)
        delay = Math.min(delay * 2, RETRY_MAX)
      }
    }
    connect()
    return () => {
      closed = true
      clearTimeout(timer)
      source?.close()
    }
  }
}

// Builds a query string. A list gives a repeated key. An undefined value gives no key.
function query(values: Record<string, unknown>): string {
  const q = new URLSearchParams()
  for (const [key, value] of Object.entries(values)) {
    if (value === undefined || value === null) continue
    if (Array.isArray(value)) for (const v of value) q.append(key, String(v))
    else q.append(key, String(value))
  }
  return q.toString()
}
