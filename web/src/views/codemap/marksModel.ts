import { computed, effect, type ReadonlySignal, type Signal, signal } from '@preact/signals'
import type { ApiClient } from '../../api/client'
import {
  isMarkKind,
  LEGACY_COST,
  PRESETS,
  type PresetName,
  presetOf,
  visibleCounts,
} from '../../codemap/marks'
import { ROOT_ID } from '../../codemap/sections'
import type { MarkCount, MarkKind, Marks } from '../../codemap/types'
import type { Loadable, Store } from '../../state/store'
import { Fetcher, type MapModel } from './model'

const MARKS_KEY = 'arbor.mapMarks'
const DEBOUNCE_MS = 120

type Settings = { on: boolean; kinds: ReadonlySet<MarkKind> }
// One `map marks` question. The key is the same for the same question.
type Question = { key: string; worktree: string; section?: string; file?: string }

function sectionQuestion(worktree: string, section: string): Question {
  return { key: `${worktree}|section|${section}`, worktree, section }
}

// The cost marks of the code map: the switch, the kinds, and the `map marks` loads for the treemap and the body.
export class MarksModel {
  readonly on: Signal<boolean>
  readonly kinds: Signal<ReadonlySet<MarkKind>>
  readonly preset: ReadonlySignal<ReturnType<typeof presetOf>>
  // The kind chip that dims the cells without that kind.
  readonly only = signal<MarkKind | undefined>(undefined)
  // The key of the resource that lights its cells.
  readonly highlight = signal<string | undefined>(undefined)
  // The marks of the zoom section, for the treemap.
  readonly level = signal<Loadable<Marks>>({ state: 'idle' })
  // The marks of the focus, for the body.
  readonly detail = signal<Loadable<Marks>>({ state: 'idle' })
  readonly changeOnly: ReadonlySignal<boolean>
  readonly flow: ReadonlySignal<Loadable<Marks>>
  // True when the flow shows the zoom section: the focus has no flow of its own.
  readonly flowFromLevel: ReadonlySignal<boolean>
  private readonly levelQuestion: ReadonlySignal<Question | undefined>
  private readonly detailQuestion: ReadonlySignal<Question | undefined>
  private readonly sameQuestion: ReadonlySignal<boolean>
  private readonly fetcher = new Fetcher()
  private readonly delay: number
  private readonly storage: Storage

  constructor(
    private readonly api: ApiClient,
    _store: Store,
    private readonly map: MapModel,
    deps: { storage: Storage; delay?: number },
  ) {
    this.storage = deps.storage
    this.delay = deps.delay ?? DEBOUNCE_MS
    const saved = loadSettings(deps.storage)
    this.on = signal(saved.on)
    this.kinds = signal(saved.kinds)
    this.preset = computed(() => presetOf(this.on.value, this.kinds.value))
    this.changeOnly = computed(() => map.effectiveScope.value === 'change')
    this.flowFromLevel = computed(() => {
      const d = this.detail.value
      return (
        d.state === 'idle' ||
        (d.state === 'ready' && d.value.nodes.length === 0 && this.level.value.state === 'ready')
      )
    })
    this.flow = computed(() => (this.flowFromLevel.value ? this.level.value : this.detail.value))
    this.levelQuestion = computed(() => {
      const worktree = map.focusWorktree.value
      const zoom = map.zoom.value
      if (!worktree || (!this.on.value && zoom === ROOT_ID && !map.rootFiles.value)) return undefined
      return sectionQuestion(worktree, zoom)
    })
    this.detailQuestion = computed(() => this.detailOf())
    this.sameQuestion = computed(() => this.detailQuestion.value?.key === this.levelQuestion.value?.key)
  }

  private detailOf(): Question | undefined {
    const worktree = this.map.focusWorktree.value
    if (!worktree || !this.on.value) return undefined
    const show = this.map.show.value
    if (show.state === 'ready' && show.value.indexers.length === 0) return undefined
    const scope = this.map.effectiveScope.value
    if (scope === 'change') return sectionQuestion(worktree, ROOT_ID)
    if (scope === 'section') {
      const section = this.map.focusSection.value
      return section === undefined ? undefined : sectionQuestion(worktree, section)
    }
    if (scope === 'entries') return sectionQuestion(worktree, this.map.focusSection.value ?? ROOT_ID)
    const file = this.map.focusPath.value
    return file === undefined ? undefined : { key: `${worktree}|file|${file}`, worktree, file }
  }

  // Loads the marks and loads them again on each change hint of the map. It gives a stop function.
  start(): () => void {
    const stops = [effect(() => this.loadLevel()), effect(() => this.loadDetail())]
    return () => {
      for (const stop of stops) stop()
    }
  }

  private ask(q: Question, o: { signal: AbortSignal }): Promise<Marks> {
    const input =
      q.file === undefined
        ? { worktree: q.worktree, section: q.section ?? ROOT_ID }
        : { worktree: q.worktree, file: q.file }
    return this.api.call('map marks', input, o)
  }

  private loadLevel(): (() => void) | undefined {
    const q = this.levelQuestion.value
    void this.map.loads.value
    if (!q) {
      this.level.value = { state: 'idle' }
      return undefined
    }
    return this.fetcher.into(this.level, q.key, (o) => this.ask(q, o))
  }

  // The detail uses the level data when it asks the same question.
  private loadDetail(): (() => void) | undefined {
    const q = this.detailQuestion.value
    void this.map.loads.value
    if (!q) {
      this.fetcher.forget(this.detail)
      this.detail.value = { state: 'idle' }
      return undefined
    }
    if (this.sameQuestion.value) {
      this.fetcher.forget(this.detail)
      this.detail.value = this.level.value
      return undefined
    }
    return this.fetcher.into(this.detail, q.key, (o) => this.ask(q, o), this.delay)
  }

  setOn(on: boolean): void {
    this.on.value = on
    this.save()
  }

  // Sets the kinds of a preset and turns the marks on.
  setPreset(p: PresetName): void {
    this.kinds.value = new Set(PRESETS[p])
    this.on.value = true
    this.save()
  }

  toggleKind(k: MarkKind): void {
    const next = new Set(this.kinds.peek())
    if (!next.delete(k)) next.add(k)
    this.kinds.value = next
    this.save()
  }

  toggleOnly(k: MarkKind): void {
    this.only.value = this.only.peek() === k ? undefined : k
  }

  toggleHighlight(key: string): void {
    this.highlight.value = this.highlight.peek() === key ? undefined : key
  }

  // The counts that the user sees: kinds that are on, and in the change scope only the counts that changed.
  visible(c: readonly MarkCount[]): MarkCount[] {
    return this.on.value ? visibleCounts(c, this.kinds.value, this.changeOnly.value) : []
  }

  private save(): void {
    try {
      this.storage.setItem(MARKS_KEY, JSON.stringify({ on: this.on.peek(), kinds: [...this.kinds.peek()] }))
    } catch {
      // Storage can be full or blocked. The settings stay in memory.
    }
  }
}

function loadSettings(storage: Storage): Settings {
  const def: Settings = { on: true, kinds: new Set(PRESETS.cost) }
  try {
    const raw = storage.getItem(MARKS_KEY)
    if (raw === null) return def
    const v: unknown = JSON.parse(raw)
    if (typeof v !== 'object' || v === null) return def
    const { on, kinds } = v as { on?: unknown; kinds?: unknown }
    if (typeof on !== 'boolean' || !Array.isArray(kinds) || !kinds.every(isMarkKind)) return def
    // The cost preset of v0.1.2 loads as the cost preset of now, so the query kinds show.
    const legacy = kinds.length === LEGACY_COST.length && LEGACY_COST.every((k) => kinds.includes(k))
    return { on, kinds: new Set(legacy ? PRESETS.cost : kinds) }
  } catch {
    return def
  }
}
