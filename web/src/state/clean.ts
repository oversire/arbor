import { computed, type ReadonlySignal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { Candidate, CleanPlan, Removal } from '../api/types'
import type { Loadable, Store, Target } from './store'

// The tab of the clean-up plan. It has no file, so the worktree and the path are fixed names.
export const CLEAN_TARGET: Target = { kind: 'clean', worktree: '.', path: 'clean-plan' }

function groupOf(c: Candidate): string {
  return c.worktree.group || c.worktree.id
}

// The default choice: each item that the server selects, and the other worktrees of its group.
export function defaultSelection(p: CleanPlan): Set<string> {
  const groups = new Set(p.items.filter((c) => c.selected).map(groupOf))
  return new Set(p.items.filter((c) => !c.blocked && groups.has(groupOf(c))).map((c) => c.worktree.id))
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// The clean-up plan: what the user selects, what the user confirms by typing, and the call that removes.
export class CleanModel {
  readonly plan = signal<Loadable<CleanPlan>>({ state: 'idle' })
  readonly selection = signal<ReadonlySet<string>>(new Set())
  // The text that the user typed for each item that needs a force: the id and the typed branch name.
  readonly typed = signal<ReadonlyMap<string, string>>(new Map())
  readonly result = signal<Removal | undefined>(undefined)
  readonly message = signal('')
  readonly busy = signal(false)
  readonly toRemove: ReadonlySignal<Candidate[]>
  readonly preview: ReadonlySignal<string[]>
  private readonly api: ApiClient
  private readonly store: Store

  constructor(deps: { api: ApiClient; store: Store }) {
    this.api = deps.api
    this.store = deps.store
    this.toRemove = computed(() => {
      const p = this.plan.value
      if (p.state !== 'ready') return []
      return p.value.items.filter((c) => this.ready(c))
    })
    this.preview = computed(() => [...new Set(this.toRemove.value.flatMap((c) => c.commands))])
  }

  // True when the item is selected, not blocked, and (when it needs a force) the user typed its branch name.
  private ready(c: Candidate): boolean {
    if (c.blocked || !this.selection.value.has(c.worktree.id)) return false
    return !c.needs_force || this.typed.value.get(c.worktree.id) === c.worktree.branch
  }

  items(): Candidate[] {
    const p = this.plan.value
    return p.state === 'ready' ? p.value.items : []
  }

  open(): void {
    this.store.open(CLEAN_TARGET)
    void this.loadPlan()
  }

  async loadPlan(): Promise<void> {
    this.plan.value = { state: 'loading' }
    try {
      const value = await this.api.call('clean plan')
      this.plan.value = { state: 'ready', value }
      this.selection.value = defaultSelection(value)
      this.typed.value = new Map()
    } catch (err) {
      const error = err instanceof ApiError ? err : new ApiError('internal', messageOf(err), 0)
      this.plan.value = { state: 'error', error }
    }
  }

  // A worktree in a group toggles with the other worktrees of its group.
  toggle(id: string): void {
    const item = this.items().find((c) => c.worktree.id === id)
    if (!item || item.blocked) return
    const group = groupOf(item)
    const ids = this.items()
      .filter((c) => !c.blocked && groupOf(c) === group)
      .map((c) => c.worktree.id)
    const next = new Set(this.selection.value)
    const on = !next.has(id)
    for (const x of ids) {
      if (on) next.add(x)
      else next.delete(x)
    }
    this.selection.value = next
  }

  typeConfirm(id: string, text: string): void {
    this.typed.value = new Map(this.typed.value).set(id, text)
  }

  async apply(): Promise<void> {
    const items = this.toRemove.value
    if (items.length === 0 || this.busy.value) return
    this.busy.value = true
    this.message.value = ''
    try {
      const worktree = items.map((c) => c.worktree.id)
      const force = items.some((c) => c.needs_force)
      this.result.value = await this.api.call('worktree remove', { worktree, force }, { confirm: true })
    } catch (err) {
      this.message.value = messageOf(err)
    } finally {
      this.busy.value = false
    }
    await this.loadPlan()
  }
}
