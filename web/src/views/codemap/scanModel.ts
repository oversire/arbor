import { computed, effect, type ReadonlySignal, type Signal, signal, untracked } from '@preact/signals'
import type { ApiClient } from '../../api/client'
import type { ScanResult } from '../../api/types'
import type { Finding } from '../../codemap/types'
import type { Loadable, Store } from '../../state/store'
import type { ExplorerModel } from '../explorerModel'
import { Fetcher, type MapModel } from './model'

// A scan can build two indexes, so it waits longer than the map.
export const SCAN_DELAY_MS = 400

export type ScanView = { result: ScanResult; tookMs: number }

type Deps = { delay?: number; now?: () => number }

const IDLE: Loadable<ScanView> = { state: 'idle' }

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

function plural(n: number): string {
  return n === 1 ? '1 finding' : `${n} findings`
}

// The cost findings of `scan` for the focus worktree and for each open Scan tab. A linked worktree scans against
// the base of its repo (diff mode). The main checkout scans in baseline mode.
export class ScanModel {
  readonly showAccepted = signal(false)
  // The reports of the focus worktree and of each open Scan tab, by worktree id.
  readonly reports: ReadonlySignal<ReadonlyMap<string, Loadable<ScanView>>>
  readonly focus: ReadonlySignal<Loadable<ScanView>>
  // The findings of the focus report, by symbol id. Accepted findings are out unless showAccepted.
  readonly byRow: ReadonlySignal<ReadonlyMap<string, readonly Finding[]>>
  // high + medium + low of the focus report, or undefined before it loads.
  readonly openCount: ReadonlySignal<number | undefined>
  private readonly slots = signal<ReadonlyMap<string, Signal<Loadable<ScanView>>>>(new Map())
  // The worktrees to scan: the focus worktree and the worktrees of the open Scan tabs.
  private readonly wanted: ReadonlySignal<string>
  private readonly tick = signal(0)
  private readonly fetcher = new Fetcher()
  private readonly delay: number
  private readonly now: () => number

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
    private readonly map: Pick<MapModel, 'focusWorktree' | 'loads' | 'findingsHint'>,
    private readonly explorer: Pick<ExplorerModel, 'worktree'>,
    deps: Deps = {},
  ) {
    this.delay = deps.delay ?? SCAN_DELAY_MS
    this.now = deps.now ?? (() => performance.now())
    this.wanted = computed(() =>
      [
        ...new Set([
          map.focusWorktree.value ?? '',
          ...store.tabs.value.filter((t) => t.target.kind === 'scan').map((t) => t.target.worktree),
        ]),
      ]
        .filter(Boolean)
        .sort()
        .join('\n'),
    )
    this.reports = computed(() => new Map([...this.slots.value].map(([id, s]) => [id, s.value])))
    this.focus = computed(() => this.reportFor(map.focusWorktree.value ?? ''))
    this.byRow = computed(() => {
      const out = new Map<string, Finding[]>()
      const f = this.focus.value
      if (f.state !== 'ready') return out
      const all = this.showAccepted.value
      for (const x of f.value.result.findings) {
        if (x.accepted && !all) continue
        const list = out.get(x.symbol)
        if (list) list.push(x)
        else out.set(x.symbol, [x])
      }
      return out
    })
    this.openCount = computed(() => {
      const f = this.focus.value
      if (f.state !== 'ready') return undefined
      const s = f.value.result.summary
      return s.high + s.medium + s.low
    })
  }

  // Loads one report for each wanted worktree, and loads it again on a hint. It gives a stop function.
  start(): () => void {
    const running = new Map<string, () => void>()
    const stop = effect(() => {
      const want = this.wanted.value.split('\n').filter(Boolean)
      untracked(() => this.sync(want, running))
    })
    return () => {
      stop()
      for (const end of running.values()) end()
      running.clear()
    }
  }

  // Stops the loads of the worktrees that are not wanted and starts one load effect for each new worktree.
  private sync(want: readonly string[], running: Map<string, () => void>): void {
    const slots = new Map(this.slots.peek())
    for (const [id, end] of running) {
      if (want.includes(id)) continue
      end()
      running.delete(id)
      slots.delete(id)
    }
    for (const id of want) {
      if (running.has(id)) continue
      const slot = slots.get(id) ?? signal<Loadable<ScanView>>(IDLE)
      slots.set(id, slot)
      running.set(
        id,
        effect(() => this.load(id, slot)),
      )
    }
    this.slots.value = slots
  }

  private load(worktree: string, slot: Signal<Loadable<ScanView>>): () => void {
    void this.map.loads.value
    void this.map.findingsHint.value
    void this.tick.value
    const accepted = this.showAccepted.value
    const base = this.baseOf(worktree)
    const key = `${worktree}|${base ?? ''}|${accepted}`
    return this.fetcher.into(
      slot,
      key,
      async (o) => {
        const t0 = this.now()
        const result = await this.api.call(
          'scan',
          { worktree, ...(base === undefined ? {} : { base }), ...(accepted ? { accepted } : {}) },
          o,
        )
        return { result, tookMs: this.now() - t0 }
      },
      this.delay,
    )
  }

  // The base ref of a linked worktree. undefined gives baseline mode: the main checkout, or a worktree with no
  // known status.
  baseOf(worktree: string): string | undefined {
    const wt = this.explorer.worktree(worktree)
    if (!wt || wt.main) return undefined
    return wt.status?.base.ref || undefined
  }

  reportFor(worktree: string): Loadable<ScanView> {
    return this.reports.value.get(worktree) ?? IDLE
  }

  async accept(worktree: string, ids: readonly string[], note?: string): Promise<boolean> {
    const base = this.baseOf(worktree)
    try {
      const out = await this.api.call('scan accept', {
        worktree,
        id: [...ids],
        ...(base === undefined ? {} : { base }),
        ...(note ? { note } : {}),
      })
      this.tick.value++
      this.store.message.value = `Accepted ${plural(out.accepted.length)}.`
      return true
    } catch (err) {
      this.store.message.value = messageOf(err)
      return false
    }
  }

  async reopen(worktree: string, ids: readonly string[]): Promise<boolean> {
    try {
      const out = await this.api.call('scan reopen', { worktree, id: [...ids] })
      this.tick.value++
      this.store.message.value = `Opened ${plural(out.reopened.length)} again.`
      return true
    } catch (err) {
      this.store.message.value = messageOf(err)
      return false
    }
  }

  // The report as Markdown for a pull request. It gives "" on an error.
  async markdown(worktree: string): Promise<string> {
    const base = this.baseOf(worktree)
    try {
      const out = await this.api.call('scan', {
        worktree,
        format: 'md',
        ...(base === undefined ? {} : { base }),
      })
      return out.markdown ?? ''
    } catch (err) {
      this.store.message.value = messageOf(err)
      return ''
    }
  }

  open(worktree: string): void {
    this.store.open({ kind: 'scan', worktree, path: 'scan' })
  }

  // "Scan · feature vs main", or "Scan · main" in baseline mode.
  title(worktree: string): string {
    const name = this.explorer.worktree(worktree)?.name ?? worktree
    const base = this.baseOf(worktree)
    return base === undefined ? `Scan · ${name}` : `Scan · ${name} vs ${base}`
  }
}
