// The layout of the flow map: IN resources, the nodes, and OUT resources in three columns. No component and no fetch here.
import { markLabel, visibleCounts } from './marks'
import type { FlowNode, MarkCount, MarkKind, MarkState, Marks, Resource } from './types'

export type FlowColumn = 'in' | 'mid' | 'out'

export type FlowCard = {
  id: string
  column: FlowColumn
  x: number
  y: number
  w: number
  h: number
  title: string
  sub: string
  state: MarkState
  ops: string[]
  labels: MarkCount[]
  node?: FlowNode
  resource?: Resource
}
export type FlowLine = { from: string; to: string; state: MarkState; d: string }
// columns gives the place of each column. more is the count of the nodes after the first FLOW_MAX_NODES.
export type FlowLayout = {
  width: number
  height: number
  columns: Record<FlowColumn, { x: number; w: number }>
  cards: FlowCard[]
  lines: FlowLine[]
  more: number
}

export const FLOW_MAX_NODES = 200
export const CARD_H = 44
const GAP_Y = 8
const GAP_X = 72
const MIN_W = 150
const MAX_W = 260

const OUT_KINDS: ReadonlySet<MarkKind> = new Set(['sql', 'file', 'out', 'exe'])
const LABEL_KINDS: ReadonlySet<MarkKind> = new Set(['loop', 'wait', 'conc', 'cpu'])
const ORDER: Record<MarkState, number> = { new: 0, changed: 1, removed: 2, same: 3 }

function columnOf(r: Resource): FlowColumn | undefined {
  if (r.kind === 'in') return 'in'
  return OUT_KINDS.has(r.kind) ? 'out' : undefined
}

const byState = (a: { state: MarkState; name: string }, b: { state: MarkState; name: string }) =>
  ORDER[a.state] - ORDER[b.state] || a.name.localeCompare(b.name)

function nodeSub(n: FlowNode): string {
  if (n.kind === 'section') return 'Section'
  if (n.file === undefined) return 'Function'
  return n.line === undefined ? n.file : `${n.file}:${n.line}`
}

export function flowLayout(
  m: Marks,
  o: { width: number; kinds: ReadonlySet<MarkKind>; changeOnly: boolean },
): FlowLayout {
  const resources = new Map<string, Resource>()
  for (const r of m.resources) if (columnOf(r) && o.kinds.has(r.kind)) resources.set(r.key, r)
  const nodes = new Map(m.nodes.map((n) => [n.id, n]))
  const nodeEnd = (e: { from: string; to: string }) => (resources.has(e.from) ? e.to : e.from)
  let edges = m.edges.filter(
    (e) => (resources.has(e.from) && nodes.has(e.to)) || (nodes.has(e.from) && resources.has(e.to)),
  )
  if (o.changeOnly) edges = edges.filter((e) => e.state !== 'same')
  const labelsOf = (n: FlowNode) =>
    visibleCounts(n.marks, o.kinds, o.changeOnly).filter((c) => LABEL_KINDS.has(c.kind))
  const linked = new Set(edges.map(nodeEnd))
  const shown = m.nodes.filter((n) => linked.has(n.id) || labelsOf(n).length > 0).sort(byState)
  const mid = shown.slice(0, FLOW_MAX_NODES)
  const kept = new Set(mid.map((n) => n.id))
  edges = edges.filter((e) => kept.has(nodeEnd(e)))
  const ends = new Set(edges.flatMap((e) => [e.from, e.to]))
  const side = (col: FlowColumn) =>
    [...resources.values()]
      .filter((r) => columnOf(r) === col && (!o.changeOnly || ends.has(r.key)))
      .sort(byState)

  const cw = Math.floor(Math.min(MAX_W, Math.max(MIN_W, (o.width - 2 * GAP_X) / 3)))
  const gap = Math.max(GAP_X, Math.floor((o.width - 3 * cw) / 2))
  const xOf: Record<FlowColumn, number> = { in: 0, mid: cw + gap, out: 2 * (cw + gap) }
  const yOf = (i: number) => i * (CARD_H + GAP_Y)

  const names = new Map<string, number>()
  for (const r of resources.values()) names.set(r.name, (names.get(r.name) ?? 0) + 1)
  const resourceCard =
    (col: FlowColumn) =>
    (r: Resource, i: number): FlowCard => ({
      id: r.key,
      column: col,
      x: xOf[col],
      y: yOf(i),
      w: cw,
      h: CARD_H,
      title: r.name,
      sub: r.dir && (names.get(r.name) ?? 0) > 1 ? `${markLabel(r.kind)} · ${r.dir}` : markLabel(r.kind),
      state: r.state,
      ops: r.ops,
      labels: [],
      resource: r,
    })
  const ins = side('in').map(resourceCard('in'))
  const outs = side('out').map(resourceCard('out'))
  const mids = mid.map<FlowCard>((n, i) => ({
    id: n.id,
    column: 'mid',
    x: xOf.mid,
    y: yOf(i),
    w: cw,
    h: CARD_H,
    title: n.name,
    sub: nodeSub(n),
    state: n.state,
    ops: [],
    labels: labelsOf(n),
    node: n,
  }))
  const cards = [...ins, ...mids, ...outs]
  const byId = new Map(cards.map((c) => [c.id, c]))

  const lines: FlowLine[] = []
  for (const e of edges) {
    const a = byId.get(e.from)
    const b = byId.get(e.to)
    if (!a || !b) continue
    const x1 = a.x + a.w
    const y1 = a.y + a.h / 2
    const x2 = b.x
    const y2 = b.y + b.h / 2
    const mx = (x1 + x2) / 2
    lines.push({
      from: e.from,
      to: e.to,
      state: e.state,
      d: `M${x1} ${y1} C${mx} ${y1} ${mx} ${y2} ${x2} ${y2}`,
    })
  }
  // Same lines first, so the lines that changed draw on top.
  lines.sort(
    (a, b) => ORDER[b.state] - ORDER[a.state] || a.from.localeCompare(b.from) || a.to.localeCompare(b.to),
  )
  const rows = Math.max(ins.length, mids.length, outs.length)
  return {
    width: 3 * cw + 2 * gap,
    height: rows === 0 ? 0 : yOf(rows) - GAP_Y,
    columns: { in: { x: xOf.in, w: cw }, mid: { x: xOf.mid, w: cw }, out: { x: xOf.out, w: cw } },
    cards,
    lines,
    more: shown.length - mid.length,
  }
}
