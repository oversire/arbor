import { MARK_KINDS, markLabel, matShort, RISKS, signOf, strongest, worstRisk } from '../../codemap/marks'
import type { Finding, MarkKind, MarkState, Outline, OutlineRow, Risk } from '../../codemap/types'

// One visible line of the call tree. level is the depth on screen. key is the path of ids joined by "/".
export type TreeRow = {
  key: string
  level: number
  row: OutlineRow
  expandable: boolean
  open: boolean
  // True when the callees of the row are in the tree or in the cache of loaded rows.
  loaded: boolean
  // The key of the parent row.
  parent?: string
  // True when the parent row calls this row in a loop.
  inLoop: boolean
  // The place among the visible siblings, for ARIA.
  posinset: number
  setsize: number
}

// prefix starts each key. base is the level of the first rows. Rows above openLevels are open by default.
// With openChanged, a row with changes below and loaded children is open by default too.
export type TreeOptions = { prefix?: string; base?: number; openLevels?: number; openChanged?: boolean }

type Node = { row: OutlineRow; kids: Node[] }

export const OPEN_DEPTH = 1

// Builds the tree from the pre-order rows. A row is the child of the nearest row above it with a lower depth.
function forest(rows: readonly OutlineRow[]): Node[] {
  const roots: Node[] = []
  const path: Node[] = []
  for (const row of rows) {
    const node: Node = { row, kids: [] }
    path.length = Math.min(path.length, row.depth)
    const parent = path[row.depth - 1]
    if (parent) parent.kids.push(node)
    else roots.push(node)
    path[row.depth] = node
  }
  return roots
}

// Gives the lines to draw. expanded has the choice of the user. children has the callees that were loaded for a
// row id: they show under that row, one level deeper.
export function treeRows(
  rows: readonly OutlineRow[],
  expanded: ReadonlyMap<string, boolean>,
  children: ReadonlyMap<string, readonly OutlineRow[]>,
  opts: TreeOptions = {},
): TreeRow[] {
  const { prefix = '', base = 0, openLevels = OPEN_DEPTH, openChanged = false } = opts
  const out: TreeRow[] = []
  const emit = (node: Node, level: number, parents: readonly string[], parent: TreeRow | undefined) => {
    const ids = [...parents, node.row.id]
    const key = prefix + ids.join('/')
    const cycle = node.row.cycle || parents.includes(node.row.id)
    const row = cycle === node.row.cycle ? node.row : { ...node.row, cycle }
    const expandable = row.children > 0 && !row.cycle && !row.outside
    const kids = kidsOf(node, children)
    const loaded = kids.length > 0
    const byDefault = level < openLevels || (openChanged && row.changed_below === true && loaded)
    const open = expandable && (expanded.get(key) ?? byDefault)
    const t: TreeRow = { key, level, row, expandable, open, loaded, inLoop: false, posinset: 0, setsize: 0 }
    if (parent) {
      t.parent = parent.key
      t.inLoop = loopsOver(parent.row, row.id)
    }
    out.push(t)
    if (!open) return
    for (const kid of kids) emit(kid, level + 1, ids, t)
  }
  for (const root of forest(rows)) emit(root, base, [], undefined)
  return placed(out)
}

// The callees of a node: the rows below it in the answer, else the loaded callees of its id.
function kidsOf(node: Node, children: ReadonlyMap<string, readonly OutlineRow[]>): Node[] {
  if (node.kids.length > 0) return node.kids
  const cached = children.get(node.row.id)
  return cached ? forest(cached) : []
}

// True when the row has a loop fact over the callee id.
function loopsOver(row: OutlineRow, id: string): boolean {
  return row.facts?.some((f) => f.kind === 'loop' && f.value === id) ?? false
}

// Sets posinset and setsize among the rows with the same parent.
function placed(rows: TreeRow[]): TreeRow[] {
  const size = new Map<string, number>()
  for (const t of rows) size.set(t.parent ?? '', (size.get(t.parent ?? '') ?? 0) + 1)
  const at = new Map<string, number>()
  return rows.map((t) => {
    const p = t.parent ?? ''
    const n = (at.get(p) ?? 0) + 1
    at.set(p, n)
    return { ...t, posinset: n, setsize: size.get(p) ?? 0 }
  })
}

// True when the row changed, has a changed mark, or has a change below it.
export function isChanged(row: OutlineRow): boolean {
  return (
    row.change !== undefined ||
    (row.marks?.some((m) => m.state !== 'same') ?? false) ||
    row.changed_below === true
  )
}

// Keeps the rows with a change.
export function changesOnly(rows: readonly TreeRow[]): TreeRow[] {
  return placed(rows.filter((t) => isChanged(t.row)))
}

export type CallsInput = {
  outline: Outline
  expanded: ReadonlyMap<string, boolean>
  children: ReadonlyMap<string, readonly OutlineRow[]>
  openLevels: number
  changesOnly: boolean
}

// The rows of the Calls table. With a root, the root is the first row and its callees are one level below it.
export function callsTree(input: CallsInput): TreeRow[] {
  const { outline, expanded, children, openLevels } = input
  const opts: TreeOptions = { openLevels, openChanged: input.changesOnly }
  const root = outline.root
  let rows: TreeRow[]
  if (!root) rows = treeRows(outline.rows, expanded, children, opts)
  else {
    const expandable = root.children > 0 && !root.cycle && !root.outside
    const open = expandable && (expanded.get(root.id) ?? true)
    const head: TreeRow = {
      key: root.id,
      level: 0,
      row: root,
      expandable,
      open,
      loaded: outline.rows.length > 0,
      inLoop: false,
      posinset: 1,
      setsize: 1,
    }
    const below = open
      ? treeRows(outline.rows, expanded, children, { ...opts, prefix: `${root.id}/`, base: 1 }).map((t) =>
          t.level === 1 ? { ...t, parent: root.id, inLoop: loopsOver(root, t.row.id) } : t,
        )
      : []
    rows = placed([head, ...below])
  }
  return input.changesOnly ? changesOnly(rows) : rows
}

export type CallsColumn = { id: string; label: string; kind?: MarkKind }

const ORDER = new Map(MARK_KINDS.map((k, i) => [k.kind, i]))

// The cost columns: the kinds that are on and in the marks or below a row. MAT comes first, then the order of
// MARK_KINDS, then the unknown kinds by name. A dbt model adds USED BY.
export function columnsOf(rows: readonly OutlineRow[], kinds: ReadonlySet<MarkKind>): CallsColumn[] {
  const found = new Set<MarkKind>()
  for (const r of rows) {
    for (const m of r.marks ?? []) if (kinds.has(m.kind)) found.add(m.kind)
    for (const b of r.below ?? []) if (kinds.has(b.kind)) found.add(b.kind)
  }
  const rank = (k: MarkKind) => (k === 'mat' ? -1 : (ORDER.get(k) ?? MARK_KINDS.length))
  const cols: CallsColumn[] = [...found]
    .sort((a, b) => rank(a) - rank(b) || (a < b ? -1 : a > b ? 1 : 0))
    .map((kind) => ({ id: kind, label: markLabel(kind), kind }))
  if (rows.some((r) => r.kind === 'model')) cols.push({ id: 'used_by', label: 'USED BY' })
  return cols
}

export function firstHeader(rows: readonly OutlineRow[]): 'CALL' | 'MODEL' {
  return rows.some((r) => r.kind === 'model') ? 'MODEL' : 'CALL'
}

export type CostCell = { text: string; state: MarkState; strike: boolean; label: string }

const STATE_TEXT: Record<MarkState, string> = {
  new: ', new',
  changed: ', changed',
  removed: ', removed',
  same: '',
}

// The cell of one kind: the own count with the sign of the change, a dot when the kind is only below a closed row,
// or nothing. label is the text for a screen reader.
export function costCell(row: OutlineRow, kind: MarkKind, open: boolean, inLoop: boolean): CostCell {
  const name = markLabel(kind)
  const own = (row.marks ?? []).filter((m) => m.kind === kind)
  if (own.length > 0) {
    const state = strongest(own.map((m) => m.state))
    const live = own.filter((m) => m.state !== 'removed')
    const strike = live.length === 0
    const loop = inLoop && kind !== 'loop' ? '↻' : ''
    const loopText = loop ? ', in a loop' : ''
    if (kind === 'mat') {
      const value = (live[0] ?? own[0])?.value ?? ''
      return {
        text: `${signOf(state)}${matShort(value)}`,
        state,
        strike,
        label: `${name}: ${value}${STATE_TEXT[state]}`,
      }
    }
    const count = strike ? own.length : live.length
    return {
      text: `${loop}${signOf(state)}${count}`,
      state,
      strike,
      label: `${name}: ${count}${STATE_TEXT[state]}${loopText}`,
    }
  }
  const below = open ? undefined : row.below?.find((b) => b.kind === kind)
  if (below)
    return {
      text: '•',
      state: below.state,
      strike: false,
      label: `${name}: under this call${STATE_TEXT[below.state]}`,
    }
  return { text: '', state: 'same', strike: false, label: `${name}: none` }
}

// The CHANGE cell: the change of the row, or "• inside" on a closed row with a change below it.
export function changeCell(row: OutlineRow, open: boolean): { text: string; state: MarkState | 'inside' } {
  switch (row.change?.kind) {
    case 'added':
      return { text: '+ new', state: 'new' }
    case 'modified':
      return { text: '~ changed', state: 'changed' }
    case 'removed':
      return { text: '− removed', state: 'removed' }
  }
  if (!open && row.changed_below) return { text: '• inside', state: 'inside' }
  return { text: '', state: 'same' }
}

// The RISK cell: the worst own finding of the row. Wide: "▲ High", plus "+n" for more findings. Narrow: "▲H".
// label is the text for a screen reader, with all rule names.
export function riskCell(
  findings: readonly Finding[] | undefined,
  narrow: boolean,
): { text: string; risk?: Risk; label: string } {
  const risk = worstRisk(findings ?? [])
  if (risk === undefined || !findings) return { text: '', label: 'No risk' }
  const r = RISKS[risk]
  const more = findings.length > 1 ? ` +${findings.length - 1}` : ''
  const text = narrow ? `${r.glyph}${r.letter}` : `${r.glyph} ${r.word}${more}`
  return { text, risk, label: `${r.word} risk: ${findings.map((f) => f.rule).join(', ')}` }
}

// The USED BY cell of a dbt model.
export function usedBy(row: OutlineRow): string {
  return row.kind === 'model' ? String(row.callers ?? 0) : ''
}

export type TreeAction = { kind: 'focus' | 'open' | 'close' | 'select' | 'go'; key: string } | undefined

// Right opens a row, then moves to its first child. Left closes a row, then moves to its parent.
function sideKey(
  key: 'ArrowRight' | 'ArrowLeft',
  rows: readonly TreeRow[],
  i: number,
  t: TreeRow,
): TreeAction {
  if (key === 'ArrowRight') {
    if (t.expandable && !t.open) return { kind: 'open', key: t.key }
    const next = rows[i + 1]
    return t.open && next?.parent === t.key ? { kind: 'focus', key: next.key } : undefined
  }
  if (t.open) return { kind: 'close', key: t.key }
  return t.parent === undefined ? undefined : { kind: 'focus', key: t.parent }
}

// The keys of the treegrid, in the row focus mode of the WAI-ARIA treegrid. A key with Alt, Ctrl or Meta passes.
export function treeKeyAction(
  e: Pick<KeyboardEvent, 'key' | 'altKey' | 'ctrlKey' | 'metaKey' | 'shiftKey'>,
  rows: readonly TreeRow[],
  at: string,
  page = 10,
): TreeAction {
  if (e.altKey || e.ctrlKey || e.metaKey || rows.length === 0) return undefined
  const i = rows.findIndex((t) => t.key === at)
  const focus = (n: number): TreeAction => {
    const t = rows[Math.max(0, Math.min(rows.length - 1, n))]
    return t && t.key !== at ? { kind: 'focus', key: t.key } : undefined
  }
  if (i < 0) return e.key.startsWith('Arrow') || e.key === 'Home' ? focus(0) : undefined
  const t = rows[i] as TreeRow
  switch (e.key) {
    case 'ArrowDown':
      return focus(i + 1)
    case 'ArrowUp':
      return focus(i - 1)
    case 'ArrowRight':
    case 'ArrowLeft':
      return sideKey(e.key, rows, i, t)
    case 'Home':
      return focus(0)
    case 'End':
      return focus(rows.length - 1)
    case 'PageDown':
      return focus(i + page)
    case 'PageUp':
      return focus(i - page)
    case ' ':
      return { kind: 'select', key: at }
    case 'Enter':
      return { kind: 'go', key: at }
  }
  return undefined
}

export type Tag = { text: string; cls?: string; title?: string }

// The small tags of a row, as text: the section (when it is not the home section), the change, test, outside and cycle.
export function tagsOf(row: OutlineRow, home: string | undefined): Tag[] {
  const tags: Tag[] = []
  if (row.section !== '' && row.section !== home) tags.push({ text: row.section })
  if (row.change) {
    const { kind, added, removed } = row.change
    tags.push({ text: `+${added} −${removed}`, cls: 'cg', title: kind })
  }
  if (row.test) tags.push({ text: 'test' })
  if (row.outside) tags.push({ text: 'outside' })
  if (row.cycle) tags.push({ text: 'cycle ↻' })
  return tags
}
