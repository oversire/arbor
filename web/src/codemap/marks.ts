// The cost marks: kinds, presets, counts and the pill layout of the treemap. No component and no fetch here.
import { ROOT_FILES, ROOT_ID, type TreemapItem } from './sections'
import type { Fact, Finding, MarkCell, MarkCount, MarkKind, MarkState, Marks, Risk } from './types'

export type MarkGroup = 'external' | 'repeat' | 'cpu' | 'query' | 'model'

export const MARK_KINDS: readonly { kind: MarkKind; label: string; group: MarkGroup; text: string }[] = [
  { kind: 'sql', label: 'SQL', group: 'external', text: 'Reads or writes a database.' },
  { kind: 'file', label: 'FILE', group: 'external', text: 'Reads or writes files.' },
  { kind: 'in', label: 'IN', group: 'external', text: 'Takes requests.' },
  { kind: 'out', label: 'OUT', group: 'external', text: 'Sends requests.' },
  { kind: 'exe', label: 'EXE', group: 'external', text: 'Runs a process.' },
  { kind: 'loop', label: 'LOOP', group: 'repeat', text: 'Calls I/O in a loop.' },
  { kind: 'wait', label: 'WAIT', group: 'repeat', text: 'Waits: sleep, timer, ticker.' },
  { kind: 'conc', label: 'CONC', group: 'cpu', text: 'Uses goroutines, channels or locks.' },
  { kind: 'cpu', label: 'CPU', group: 'cpu', text: 'Uses much CPU: regexp, reflect, sort, hash.' },
  { kind: 'join', label: 'JOIN', group: 'query', text: 'Joins tables.' },
  {
    kind: 'scan',
    label: 'SCAN',
    group: 'query',
    text: 'Reads a full table, or filters with a function on a column.',
  },
  { kind: 'star', label: 'STAR', group: 'query', text: 'Selects all columns.' },
  { kind: 'sort', label: 'SORT', group: 'query', text: 'Sorts: ORDER BY, DISTINCT, UNION or a window.' },
  {
    kind: 'mat',
    label: 'MAT',
    group: 'model',
    text: 'Builds a model: table, view, incremental or ephemeral.',
  },
]

export const MARK_GROUPS: readonly { group: MarkGroup; title: string }[] = [
  { group: 'external', title: 'External systems' },
  { group: 'repeat', title: 'Repeats and delays' },
  { group: 'cpu', title: 'Concurrency and CPU' },
  { group: 'query', title: 'Queries' },
  { group: 'model', title: 'Models' },
]

export type PresetName = 'cost' | 'io' | 'all' | 'none'
export type PresetState = PresetName | 'custom' | 'off'

export const PRESETS: Record<PresetName, readonly MarkKind[]> = {
  cost: ['sql', 'file', 'in', 'out', 'exe', 'loop', 'wait', 'join', 'scan', 'star', 'sort', 'mat'],
  io: ['sql', 'file', 'in', 'out', 'exe'],
  all: MARK_KINDS.map((k) => k.kind),
  none: [],
}

// The cost preset of v0.1.2. A saved setting with exactly these kinds loads as the cost preset of now.
export const LEGACY_COST: readonly MarkKind[] = ['sql', 'file', 'in', 'out', 'exe', 'loop', 'wait']

export const PRESET_LABELS: Record<PresetState, string> = {
  cost: 'Cost',
  io: 'I/O only',
  all: 'All',
  none: 'None',
  custom: 'Custom',
  off: 'Off',
}

const LABELS = new Map(MARK_KINDS.map((k) => [k.kind, k.label]))

export function markLabel(k: MarkKind): string {
  return LABELS.get(k) ?? k.toUpperCase()
}

export function isMarkKind(v: unknown): v is MarkKind {
  return typeof v === 'string' && LABELS.has(v as MarkKind)
}

export function presetOf(on: boolean, kinds: ReadonlySet<MarkKind>): PresetState {
  if (!on) return 'off'
  for (const name of ['cost', 'io', 'all', 'none'] as const) {
    const p = PRESETS[name]
    if (p.length === kinds.size && p.every((k) => kinds.has(k))) return name
  }
  return 'custom'
}

export function visibleCounts(
  c: readonly MarkCount[],
  kinds: ReadonlySet<MarkKind>,
  changeOnly: boolean,
): MarkCount[] {
  return c.filter(
    (m) => kinds.has(m.kind) && (m.count > 0 || m.removed > 0) && !(changeOnly && m.state === 'same'),
  )
}

export function signOf(s: MarkState): '+' | '~' | '−' | '' {
  return s === 'new' ? '+' : s === 'changed' ? '~' : s === 'removed' ? '−' : ''
}

// The shape, the word and the letter of each risk. The color is never the only signal.
export const RISKS: Record<Risk, { glyph: string; word: string; letter: string; rank: number }> = {
  high: { glyph: '▲', word: 'High', letter: 'H', rank: 3 },
  medium: { glyph: '◆', word: 'Medium', letter: 'M', rank: 2 },
  low: { glyph: '●', word: 'Low', letter: 'L', rank: 1 },
  gain: { glyph: '○', word: 'Gain', letter: 'G', rank: 0 },
}

// The risk with the highest rank, or undefined for no finding.
export function worstRisk(findings: readonly Finding[]): Risk | undefined {
  let best: Risk | undefined
  for (const f of findings) if (best === undefined || RISKS[f.risk].rank > RISKS[best].rank) best = f.risk
  return best
}

// The text of a review note for a finding.
export function findingNote(f: Finding): string {
  return `${RISKS[f.risk].word} risk, ${f.rule}: ${f.detail} Check: ${f.check}`
}

const STRENGTH: Record<MarkState, number> = { new: 3, changed: 2, removed: 1, same: 0 }

// The strongest state: new, then changed, then removed, then same.
export function strongest(states: Iterable<MarkState>): MarkState {
  let best: MarkState = 'same'
  for (const s of states) if (STRENGTH[s] > STRENGTH[best]) best = s
  return best
}

// The state of a merged group, the same rule as the Go side: no head marks is removed, no base marks is new.
function groupState(c: MarkCount, states: MarkState[]): MarkState {
  if (c.count === 0 && c.removed > 0) return 'removed'
  if (states.every((s) => s === 'new')) return 'new'
  return c.new + c.changed + c.removed > 0 ? strongest(states) : 'same'
}

// Adds the counts of each kind. The order of the kinds is the order of MARK_KINDS, then the unknown kinds by name.
export function mergeCounts(list: readonly (readonly MarkCount[])[]): MarkCount[] {
  const sum = new Map<MarkKind, { c: MarkCount; states: MarkState[] }>()
  for (const counts of list) {
    for (const m of counts) {
      const cur = sum.get(m.kind)
      if (!cur) {
        sum.set(m.kind, { c: { ...m }, states: [m.state] })
        continue
      }
      cur.c.count += m.count
      cur.c.new += m.new
      cur.c.changed += m.changed
      cur.c.removed += m.removed
      cur.states.push(m.state)
    }
  }
  const out: MarkCount[] = []
  const unknown = [...sum.keys()].filter((k) => !LABELS.has(k)).sort()
  for (const kind of [...MARK_KINDS.map((k) => k.kind), ...unknown]) {
    const hit = sum.get(kind)
    if (hit) out.push({ ...hit.c, state: groupState(hit.c, hit.states) })
  }
  return out
}

// The same table as codemap.MarkKindOf. net comes from Go indexer 1 only.
const FACT_KINDS: Record<string, MarkKind> = {
  db: 'sql',
  disk: 'file',
  in: 'in',
  out: 'out',
  net: 'out',
  proc: 'exe',
  loop: 'loop',
  wait: 'wait',
  conc: 'conc',
  cpu: 'cpu',
  join: 'join',
  scan: 'scan',
  star: 'star',
  sort: 'sort',
  mat: 'mat',
  jinja: 'loop',
}

export function markKindOf(f: Fact): MarkKind | undefined {
  return Object.hasOwn(FACT_KINDS, f.kind) ? FACT_KINDS[f.kind] : undefined
}

// The short text of a materialization: incremental gives incr, ephemeral gives eph.
export function matShort(value: string): string {
  return value === 'incremental' ? 'incr' : value === 'ephemeral' ? 'eph' : value
}

// The file cells of a level, in id order.
export function rootFileCells(cells: readonly MarkCell[]): MarkCell[] {
  return cells.filter((c) => c.kind === 'file').sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
}

// The treemap items of a level. At the root, the own files of the root become one "Root files · N" item.
export function cellItems(cells: readonly MarkCell[], root: boolean): TreemapItem[] {
  const items: TreemapItem[] = []
  for (const c of cells) {
    if (root && c.kind === 'file') continue
    items.push({ id: c.id, name: c.name, value: c.lines, changed: c.changed, kind: c.kind, marks: c.marks })
  }
  const files = root ? rootFileCells(cells) : []
  if (files.length > 0) {
    items.push({
      id: ROOT_ID,
      name: `${ROOT_FILES} · ${files.length}`,
      value: files.reduce((n, c) => n + c.lines, 0),
      changed: files.reduce((n, c) => n + c.changed, 0),
      kind: 'files',
      marks: mergeCounts(files.map((c) => c.marks)),
    })
  }
  return items
}

// The ids of the treemap items that hold a resource. The "Root files" item is lit when a root file uses it.
export function litIds(m: Marks, key: string | undefined, root: boolean): ReadonlySet<string> {
  const res = key === undefined ? undefined : m.resources.find((r) => r.key === key)
  if (!res) return new Set()
  const out = new Set([...res.cells, ...res.files])
  const files = new Set(m.cells.filter((c) => c.kind === 'file').map((c) => c.id))
  if (root && res.cells.some((id) => files.has(id))) out.add(ROOT_ID)
  return out
}

export type PillFit =
  | {
      mode: 'pills'
      pills: { kind: MarkKind; text: string; x: number; w: number; state: MarkState }[]
      more: number
    }
  | { mode: 'square'; state: MarkState }
  | { mode: 'none' }

export const PILL_CHAR = 6.4
const PILL_PAD = 8
const PILL_GAP = 3
const PILL_LEFT = 5
const MIN_W = 44
const MIN_H = 32

// The pills of a cell in one row below the name. A small cell gets one square in the strongest state.
export function pillFit(w: number, h: number, marks: readonly MarkCount[]): PillFit {
  if (marks.length === 0) return { mode: 'none' }
  if (w < MIN_W || h < MIN_H) return { mode: 'square', state: strongest(marks.map((m) => m.state)) }
  const right = w - PILL_LEFT
  const all = marks.map((m) => {
    const text = `${signOf(m.state)}${markLabel(m.kind)}`
    return { kind: m.kind, text, w: text.length * PILL_CHAR + PILL_PAD, state: m.state }
  })
  for (let n = all.length; n >= 0; n--) {
    const more = all.length - n
    // The "…N" text after the pills needs room too.
    const tail = more > 0 ? (String(more).length + 1) * PILL_CHAR + PILL_GAP : 0
    let x = PILL_LEFT
    const pills: Extract<PillFit, { mode: 'pills' }>['pills'] = []
    for (const p of all.slice(0, n)) {
      pills.push({ ...p, x })
      x += p.w + PILL_GAP
    }
    if (x - PILL_GAP + tail <= right || n === 0) return { mode: 'pills', pills, more }
  }
  return { mode: 'none' }
}
