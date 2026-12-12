import { computed, type ReadonlySignal, signal } from '@preact/signals'
import type { Store } from '../../state/store'
import { toUrl, type UrlWindow } from '../../state/url'
import type { MapModel } from './model'

export const HISTORY_CAP = 50

export type HistoryChange =
  | { kind: 'push'; id: number; first: boolean }
  | { kind: 'move'; id: number; by: number }

type Step<T> = { id: number; entry: T }

// The steps of the code map: a list with a cap, and the current step.
export class MapHistory<T> {
  readonly canBack: ReadonlySignal<boolean>
  readonly canForward: ReadonlySignal<boolean>
  // at is the step from 1 (0 when empty), size is the count of steps.
  readonly place: ReadonlySignal<{ at: number; size: number }>
  private readonly steps = signal<readonly Step<T>[]>([])
  private readonly at = signal(-1)
  private readonly listeners = new Set<(c: HistoryChange) => void>()
  private nextId = 1

  constructor(
    private readonly same: (a: T, b: T) => boolean,
    private readonly cap = HISTORY_CAP,
  ) {
    this.canBack = computed(() => this.at.value > 0)
    this.canForward = computed(() => this.at.value < this.steps.value.length - 1)
    this.place = computed(() => ({ at: this.at.value + 1, size: this.steps.value.length }))
  }

  get size(): number {
    return this.steps.peek().length
  }

  current(): Step<T> | undefined {
    return this.steps.peek()[this.at.peek()]
  }

  // Adds a step after the current step and drops the forward steps. An equal step adds nothing.
  push(entry: T): boolean {
    const cur = this.current()
    if (cur && this.same(cur.entry, entry)) return false
    const first = cur === undefined
    const step = { id: this.nextId++, entry }
    const steps = [...this.steps.peek().slice(0, this.at.peek() + 1), step]
    if (steps.length > this.cap) steps.splice(0, steps.length - this.cap)
    this.steps.value = steps
    this.at.value = steps.length - 1
    this.send({ kind: 'push', id: step.id, first })
    return true
  }

  back(): T | undefined {
    return this.move(this.at.peek() - 1)
  }

  forward(): T | undefined {
    return this.move(this.at.peek() + 1)
  }

  // Moves to the step with this id. An id older than the oldest kept step moves to the oldest step.
  moveTo(id: number): T | undefined {
    const steps = this.steps.peek()
    const oldest = steps[0]
    if (!oldest) return undefined
    const to = id < oldest.id ? 0 : steps.findIndex((s) => s.id === id)
    if (to < 0 || to === this.at.peek()) return undefined
    return this.move(to)
  }

  listen(fn: (c: HistoryChange) => void): () => void {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  private move(to: number): T | undefined {
    const step = this.steps.peek()[to]
    if (!step) return undefined
    const by = to - this.at.peek()
    this.at.value = to
    this.send({ kind: 'move', id: step.id, by })
    return step.entry
  }

  private send(c: HistoryChange): void {
    for (const fn of this.listeners) fn(c)
  }
}

// The mouse side buttons: 3 is back and 4 is forward.
export function historyButton(e: Pick<MouseEvent, 'button'>): 'back' | 'forward' | undefined {
  if (e.button === 3) return 'back'
  if (e.button === 4) return 'forward'
  return undefined
}

// Runs a mouse side button. preventDefault stops the page history of the browser. go is false on the press.
export function sideButton(map: Pick<MapModel, 'back' | 'forward'>, e: MouseEvent, go: boolean): void {
  const to = historyButton(e)
  if (!to) return
  e.preventDefault()
  if (!go) return
  if (to === 'back') map.back()
  else map.forward()
}

export type MapNav = Pick<MapModel, 'history' | 'moveTo'>

type PageState = { arborPage?: unknown; arborMap?: unknown }

// Makes one browser history entry for each map step, so the browser buttons also move through the steps.
export function syncBrowserHistory(map: MapNav, store: Store, win: UrlWindow): () => void {
  const page = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
  let popping = false
  const stopListen = map.history.listen((c) => {
    if (c.kind === 'move') {
      if (!popping) win.history.go(c.by)
      return
    }
    const state = { arborPage: page, arborMap: c.id }
    const url = toUrl(store.snapshot(), win.location.search)
    if (c.first) win.history.replaceState(state, '', url)
    else win.history.pushState(state, '', url)
  })
  const onPop = (e: Event) => {
    const s = (e as PopStateEvent).state as PageState | null
    if (s?.arborPage !== page || typeof s.arborMap !== 'number') return
    popping = true
    try {
      map.moveTo(s.arborMap)
    } finally {
      popping = false
    }
  }
  win.addEventListener('popstate', onPop)
  return () => {
    stopListen()
    win.removeEventListener('popstate', onPop)
  }
}
