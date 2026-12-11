import { describe, expect, it } from 'vitest'
import { CARD_H, FLOW_MAX_NODES, flowLayout } from './flow'
import { PRESETS } from './marks'
import type { FlowNode, MarkKind, Marks } from './types'

const fixtures = import.meta.glob('../../../codemap/testdata/fixtures/marks/sample.json', {
  eager: true,
  import: 'default',
})
const sample = () => structuredClone(Object.values(fixtures)[0]) as Marks

const cost: ReadonlySet<MarkKind> = new Set(PRESETS.cost)
const all: ReadonlySet<MarkKind> = new Set(PRESETS.all)
const opts = (over: Partial<{ kinds: ReadonlySet<MarkKind>; changeOnly: boolean }> = {}) => ({
  width: 900,
  kinds: cost,
  changeOnly: false,
  ...over,
})

const ids = (l: ReturnType<typeof flowLayout>, column: string) =>
  l.cards.filter((c) => c.column === column).map((c) => c.id)

describe('flowLayout', () => {
  it('puts in resources left and sql, file, out and exe resources right', () => {
    const l = flowLayout(sample(), opts())
    expect(ids(l, 'in')).toEqual(['in:HTTP server'])
    expect(ids(l, 'out').sort()).toEqual(['exe:tar', 'file:os.WriteFile', 'sql:events@events'])
    expect(ids(l, 'mid').sort()).toEqual(['Events', 'Store'])
    expect(l.lines).toHaveLength(4)
    expect(l.cards.find((c) => c.id === 'sql:events@events')?.ops).toEqual(['D', 'R'])
  })

  it('shows a node for a label that is on, with its labels', () => {
    expect(ids(flowLayout(sample(), opts({ kinds: all })), 'mid')).toContain('_unassigned')
    const events = flowLayout(sample(), opts()).cards.find((c) => c.id === 'Events')
    expect(events?.labels.map((x) => x.kind)).toEqual(['loop', 'wait'])
  })

  it('removes the cards and the lines of a kind that is off', () => {
    const kinds = new Set(PRESETS.cost.filter((k) => k !== 'sql'))
    const l = flowLayout(sample(), opts({ kinds }))
    expect(l.cards.some((c) => c.resource?.kind === 'sql')).toBe(false)
    expect(l.lines.some((x) => x.to === 'sql:events@events')).toBe(false)
    expect(l.lines).toHaveLength(3)
  })

  it('keeps only the lines that changed in change-only mode', () => {
    const m = sample()
    const edge = m.edges.find((e) => e.to === 'exe:tar')
    if (edge) edge.state = 'new'
    const l = flowLayout(m, opts({ changeOnly: true }))
    expect(l.lines.map((x) => `${x.from}>${x.to}`)).toEqual(['Store>exe:tar'])
    expect(l.lines.every((x) => x.state !== 'same')).toBe(true)
    expect(l.cards.map((c) => c.id).sort()).toEqual(['Store', 'exe:tar'])
  })

  it('puts new before same in a column', () => {
    const m = sample()
    const res = m.resources.find((r) => r.key === 'sql:events@events')
    if (res) res.state = 'new'
    const node = m.nodes.find((n) => n.id === 'Store')
    if (node) node.state = 'new'
    const l = flowLayout(m, opts())
    expect(ids(l, 'out')[0]).toBe('sql:events@events')
    expect(ids(l, 'mid')).toEqual(['Store', 'Events'])
    const ys = l.cards.filter((c) => c.column === 'mid').map((c) => c.y)
    expect(ys).toEqual([0, CARD_H + 8])
  })

  it('starts each line at the right edge of its source card', () => {
    const l = flowLayout(sample(), opts())
    for (const line of l.lines) {
      const from = l.cards.find((c) => c.id === line.from)
      const to = l.cards.find((c) => c.id === line.to)
      if (!from || !to) throw new Error(`no card for ${line.from} or ${line.to}`)
      expect(line.d.startsWith(`M${from.x + from.w} ${from.y + from.h / 2} `)).toBe(true)
      expect(line.d.endsWith(` ${to.x} ${to.y + to.h / 2}`)).toBe(true)
    }
  })

  it('gives the same layout for the same input', () => {
    expect(flowLayout(sample(), opts())).toEqual(flowLayout(sample(), opts()))
  })

  it(`shows at most ${FLOW_MAX_NODES} nodes and counts the rest`, () => {
    const m = sample()
    const extra: FlowNode[] = Array.from({ length: FLOW_MAX_NODES + 5 }, (_, i) => ({
      id: `n${String(i).padStart(3, '0')}`,
      kind: 'symbol',
      name: `n${String(i).padStart(3, '0')}`,
      state: 'same',
      marks: [{ kind: 'wait', count: 1, new: 0, changed: 0, removed: 0, state: 'same' }],
    }))
    m.nodes = [...m.nodes, ...extra]
    const l = flowLayout(m, opts())
    expect(ids(l, 'mid')).toHaveLength(FLOW_MAX_NODES)
    expect(l.more).toBe(7)
  })
})
