import { describe, expect, it } from 'vitest'
import type { Finding, Mark, Outline, OutlineRow } from '../../codemap/types'
import {
  callsTree,
  changeCell,
  changesOnly,
  columnsOf,
  costCell,
  riskCell,
  type TreeRow,
  tagsOf,
  treeKeyAction,
  treeRows,
  usedBy,
} from './outlineTree'

function row(id: string, depth: number, over: Partial<OutlineRow> = {}): OutlineRow {
  return {
    id,
    depth,
    name: id,
    kind: 'func',
    file: 'a.go',
    line: 1,
    section: 'S',
    test: false,
    test_count: 0,
    children: 0,
    outside: false,
    cycle: false,
    ...over,
  }
}

// a (depth 0) calls b, b calls c. Only two levels came with the answer.
const rows = [row('a', 0, { children: 2 }), row('b', 1, { children: 1 }), row('d', 1)]

describe('treeRows', () => {
  it('opens rows at depth 0 and closes the rest', () => {
    const t = treeRows(rows, new Map(), new Map())
    expect(t.map((r) => [r.key, r.level, r.open])).toEqual([
      ['a', 0, true],
      ['a/b', 1, false],
      ['a/d', 1, false],
    ])
  })

  it('keys a row by the path of ids', () => {
    expect(treeRows(rows, new Map(), new Map()).map((r) => r.key)).toEqual(['a', 'a/b', 'a/d'])
    expect(treeRows(rows, new Map(), new Map(), { prefix: 'up:' }).map((r) => r.key)[0]).toBe('up:a')
  })

  it('follows the choice of the user', () => {
    const closed = treeRows(rows, new Map([['a', false]]), new Map())
    expect(closed.map((r) => r.key)).toEqual(['a'])
    expect(closed[0]?.open).toBe(false)
    const opened = treeRows(rows, new Map([['a/b', true]]), new Map())
    expect(opened.find((r) => r.key === 'a/b')?.open).toBe(true)
  })

  it('shows loaded children one level deeper', () => {
    const loaded = new Map([['b', [row('c', 0, { children: 1 }), row('e', 1)]]])
    const t = treeRows(rows, new Map([['a/b', true]]), loaded)
    expect(t.map((r) => [r.key, r.level])).toEqual([
      ['a', 0],
      ['a/b', 1],
      ['a/b/c', 2],
      ['a/d', 1],
    ])
    expect(t.find((r) => r.key === 'a/b')?.loaded).toBe(true)
    expect(t.find((r) => r.key === 'a/d')?.loaded).toBe(false)
  })

  it('marks a row with a parent of the same id as a cycle', () => {
    const loaded = new Map([['b', [row('a', 0, { children: 2 })]]])
    const t = treeRows(
      rows,
      new Map([
        ['a/b', true],
        ['a/b/a', true],
      ]),
      loaded,
    )
    const again = t.find((r) => r.key === 'a/b/a')
    expect(again?.row.cycle).toBe(true)
    expect(again?.expandable).toBe(false)
    expect(again?.open).toBe(false)
  })

  it('never opens a cycle row or an outside row', () => {
    const t = treeRows(
      [row('a', 0, { children: 3, cycle: true }), row('x', 0, { children: 3, outside: true })],
      new Map([
        ['a', true],
        ['x', true],
      ]),
      new Map(),
    )
    expect(t.map((r) => [r.expandable, r.open])).toEqual([
      [false, false],
      [false, false],
    ])
  })

  it('makes a root of each row at depth 0', () => {
    const t = treeRows([row('a', 0), row('b', 0)], new Map(), new Map())
    expect(t.map((r) => r.level)).toEqual([0, 0])
  })
})

describe('tagsOf', () => {
  it('lists the section only when it is not the home section', () => {
    expect(tagsOf(row('a', 0), 'S')).toEqual([])
    expect(tagsOf(row('a', 0), 'Other').map((t) => t.text)).toEqual(['S'])
  })

  it('writes the change, test, outside and cycle as text', () => {
    const t = tagsOf(
      row('a', 0, {
        change: { kind: 'modified', added: 2, removed: 1 },
        test: true,
        outside: true,
        cycle: true,
      }),
      'S',
    )
    expect(t.map((x) => x.text)).toEqual(['+2 −1', 'test', 'outside', 'cycle ↻'])
  })
})

const mk = (kind: string, state: Mark['state'], value = 'v'): Mark => ({
  kind,
  fact: kind,
  value,
  line: 3,
  state,
})

describe('treeRows options', () => {
  it('sets inLoop from a loop fact of the parent', () => {
    const t = treeRows(
      [
        row('a', 0, { children: 2, facts: [{ kind: 'loop', value: 'b', line: 2, src: 'static' }] }),
        row('b', 1),
        row('d', 1),
      ],
      new Map(),
      new Map(),
    )
    expect(t.map((r) => [r.key, r.inLoop, r.parent])).toEqual([
      ['a', false, undefined],
      ['a/b', true, 'a'],
      ['a/d', false, 'a'],
    ])
  })

  it('gives posinset and setsize of the visible siblings', () => {
    const t = treeRows([row('a', 0, { children: 1 }), row('b', 1), row('c', 0)], new Map(), new Map())
    expect(t.map((r) => [r.key, r.posinset, r.setsize])).toEqual([
      ['a', 1, 2],
      ['a/b', 1, 1],
      ['c', 2, 2],
    ])
  })

  it('opens all rows above openLevels', () => {
    const deep = [row('a', 0, { children: 1 }), row('b', 1, { children: 1 }), row('c', 2, { children: 1 })]
    expect(treeRows(deep, new Map(), new Map(), { openLevels: 2 }).map((r) => r.open)).toEqual([
      true,
      true,
      false,
    ])
    expect(treeRows(deep, new Map(), new Map(), { openLevels: 0 }).map((r) => r.key)).toEqual(['a'])
  })

  it('opens a changed row only when its children are loaded', () => {
    const list = [row('a', 0, { children: 1 }), row('b', 1, { children: 1, changed_below: true })]
    const opts = { openChanged: true }
    expect(treeRows(list, new Map(), new Map(), opts).find((r) => r.key === 'a/b')?.open).toBe(false)
    const loaded = new Map([['b', [row('c', 0)]]])
    const t = treeRows(list, new Map(), loaded, opts)
    expect(t.find((r) => r.key === 'a/b')?.open).toBe(true)
    expect(t.map((r) => r.key)).toContain('a/b/c')
  })
})

function outline(over: Partial<Outline> = {}): Outline {
  return { schema: 2, focus: { kind: 'symbol', id: 'r' }, title: 'r', rows: rows, ...over }
}

describe('callsTree', () => {
  const root = row('r', 0, { children: 2, facts: [{ kind: 'loop', value: 'd', line: 2, src: 'static' }] })
  const input = { expanded: new Map(), children: new Map(), openLevels: 1, changesOnly: false }

  it('puts the root at level 0 and its callees at level 1', () => {
    const t = callsTree({ ...input, outline: outline({ root }) })
    expect(t.map((r) => [r.key, r.level, r.parent])).toEqual([
      ['r', 0, undefined],
      ['r/a', 1, 'r'],
    ])
    expect(t[0]?.open).toBe(true)
  })

  it('sets inLoop of a callee from the root', () => {
    const t = callsTree({ ...input, outline: outline({ root, rows: [row('a', 0), row('d', 0)] }) })
    expect(t.map((r) => [r.key, r.inLoop])).toEqual([
      ['r', false],
      ['r/a', false],
      ['r/d', true],
    ])
  })

  it('hides the rows under a closed root', () => {
    const t = callsTree({ ...input, expanded: new Map([['r', false]]), outline: outline({ root }) })
    expect(t.map((r) => r.key)).toEqual(['r'])
  })

  it('gives the rows as they are with no root', () => {
    expect(callsTree({ ...input, outline: outline() }).map((r) => r.key)).toEqual(['a', 'a/b', 'a/d'])
  })
})

describe('changesOnly', () => {
  it('keeps the rows with a change, a changed mark or a change below', () => {
    const t = treeRows(
      [
        row('a', 0, { children: 3, changed_below: true }),
        row('b', 1, { change: { kind: 'added', added: 3, removed: 0 } }),
        row('c', 1, { marks: [mk('sql', 'same')] }),
        row('d', 1, { marks: [mk('sql', 'changed')] }),
      ],
      new Map(),
      new Map(),
    )
    const kept = changesOnly(t)
    expect(kept.map((r) => [r.key, r.posinset, r.setsize])).toEqual([
      ['a', 1, 1],
      ['a/b', 1, 2],
      ['a/d', 2, 2],
    ])
  })
})

describe('columnsOf', () => {
  const all = new Set(['sql', 'file', 'loop', 'mat', 'join', 'odd'])
  it('gives the kinds of the marks and below, MAT first', () => {
    const list = [
      row('a', 0, {
        marks: [mk('loop', 'same'), mk('sql', 'new')],
        below: [{ kind: 'file', count: 1, state: 'same' }],
      }),
      row('b', 0, { marks: [mk('join', 'same'), mk('mat', 'same', 'table')] }),
    ]
    expect(columnsOf(list, all).map((c) => c.label)).toEqual(['MAT', 'SQL', 'FILE', 'LOOP', 'JOIN'])
  })
  it('leaves out a kind that is off', () => {
    expect(columnsOf([row('a', 0, { marks: [mk('conc', 'same')] })], all)).toEqual([])
  })
  it('puts an unknown kind last', () => {
    const list = [row('a', 0, { marks: [mk('odd', 'same'), mk('sql', 'same')] })]
    expect(columnsOf(list, all).map((c) => c.id)).toEqual(['sql', 'odd'])
  })
  it('adds USED BY only with a model row', () => {
    expect(columnsOf([row('m', 0, { kind: 'model' })], all)).toEqual([{ id: 'used_by', label: 'USED BY' }])
    expect(columnsOf([row('f', 0)], all)).toEqual([])
    expect(usedBy(row('m', 0, { kind: 'model', callers: 4 }))).toBe('4')
    expect(usedBy(row('f', 0, { callers: 4 }))).toBe('')
  })
})

describe('costCell', () => {
  it('gives the own count with the sign of the change', () => {
    expect(costCell(row('a', 0, { marks: [mk('sql', 'new')] }), 'sql', true, false)).toEqual({
      text: '+1',
      state: 'new',
      strike: false,
      label: 'SQL: 1, new',
    })
    expect(
      costCell(row('a', 0, { marks: [mk('sql', 'changed'), mk('sql', 'same')] }), 'sql', true, false).text,
    ).toBe('~2')
  })
  it('strikes a kind with only removed marks', () => {
    const c = costCell(row('a', 0, { marks: [mk('sql', 'removed')] }), 'sql', true, false)
    expect([c.text, c.strike, c.state]).toEqual(['−1', true, 'removed'])
  })
  it('adds ↻ in a loop, but not to LOOP', () => {
    expect(costCell(row('a', 0, { marks: [mk('sql', 'new')] }), 'sql', true, true).text).toBe('↻+1')
    expect(costCell(row('a', 0, { marks: [mk('loop', 'same')] }), 'loop', true, true).text).toBe('1')
  })
  it('gives a dot for a kind only below a closed row', () => {
    const r = row('a', 0, { below: [{ kind: 'sql', count: 2, state: 'changed' }] })
    expect(costCell(r, 'sql', false, false)).toEqual({
      text: '•',
      state: 'changed',
      strike: false,
      label: 'SQL: under this call, changed',
    })
    expect(costCell(r, 'sql', true, false)).toEqual({
      text: '',
      state: 'same',
      strike: false,
      label: 'SQL: none',
    })
  })
  it('gives the short materialization for MAT', () => {
    expect(costCell(row('m', 0, { marks: [mk('mat', 'new', 'incremental')] }), 'mat', true, false).text).toBe(
      '+incr',
    )
  })
})

describe('changeCell', () => {
  it('gives the change of the row', () => {
    expect(changeCell(row('a', 0, { change: { kind: 'added', added: 1, removed: 0 } }), true).text).toBe(
      '+ new',
    )
    expect(changeCell(row('a', 0, { change: { kind: 'modified', added: 1, removed: 1 } }), true).text).toBe(
      '~ changed',
    )
  })
  it('gives "• inside" only on a closed row with a change below', () => {
    const r = row('a', 0, { children: 1, changed_below: true })
    expect(changeCell(r, false)).toEqual({ text: '• inside', state: 'inside' })
    expect(changeCell(r, true)).toEqual({ text: '', state: 'same' })
  })
})

describe('treeKeyAction', () => {
  const key = (k: string, o: { altKey?: boolean } = {}) => ({
    key: k,
    altKey: o.altKey ?? false,
    ctrlKey: false,
    metaKey: false,
    shiftKey: false,
  })
  const list = [
    row('a', 0, { children: 2 }),
    row('b', 1, { children: 1 }),
    row('d', 1),
    ...Array.from({ length: 12 }, (_, i) => row(`z${i}`, 0)),
  ]
  const t: TreeRow[] = treeRows(list, new Map(), new Map())
  it('moves down and up', () => {
    expect(treeKeyAction(key('ArrowDown'), t, 'a')).toEqual({ kind: 'focus', key: 'a/b' })
    expect(treeKeyAction(key('ArrowUp'), t, 'a/b')).toEqual({ kind: 'focus', key: 'a' })
    expect(treeKeyAction(key('ArrowUp'), t, 'a')).toBeUndefined()
  })
  it('opens with Right, then moves to the first child', () => {
    expect(treeKeyAction(key('ArrowRight'), t, 'a/b')).toEqual({ kind: 'open', key: 'a/b' })
    expect(treeKeyAction(key('ArrowRight'), t, 'a')).toEqual({ kind: 'focus', key: 'a/b' })
    expect(treeKeyAction(key('ArrowRight'), t, 'a/d')).toBeUndefined()
  })
  it('closes with Left, then moves to the parent', () => {
    expect(treeKeyAction(key('ArrowLeft'), t, 'a')).toEqual({ kind: 'close', key: 'a' })
    expect(treeKeyAction(key('ArrowLeft'), t, 'a/d')).toEqual({ kind: 'focus', key: 'a' })
  })
  it('goes to the first and the last row, and 10 rows with PageDown', () => {
    expect(treeKeyAction(key('Home'), t, 'a/d')).toEqual({ kind: 'focus', key: 'a' })
    expect(treeKeyAction(key('End'), t, 'a')).toEqual({ kind: 'focus', key: 'z11' })
    expect(treeKeyAction(key('PageDown'), t, 'a')).toEqual({ kind: 'focus', key: 'z7' })
    expect(treeKeyAction(key('PageUp'), t, 'z7')).toEqual({ kind: 'focus', key: 'a' })
  })
  it('selects with Space and goes with Enter', () => {
    expect(treeKeyAction(key(' '), t, 'a/b')).toEqual({ kind: 'select', key: 'a/b' })
    expect(treeKeyAction(key('Enter'), t, 'a/b')).toEqual({ kind: 'go', key: 'a/b' })
  })
  it('passes Alt+Left, so the history goes back', () => {
    expect(treeKeyAction(key('ArrowLeft', { altKey: true }), t, 'a')).toBeUndefined()
  })
})

describe('riskCell', () => {
  const f = (risk: Finding['risk'], rule: string) => ({ risk, rule }) as Finding
  it('shows the worst risk with its word', () => {
    expect(riskCell([f('high', 'sql-in-loop')], false)).toEqual({
      text: '▲ High',
      risk: 'high',
      label: 'High risk: sql-in-loop',
    })
  })
  it('adds the count of the other findings', () => {
    const c = riskCell([f('medium', 'net-in-request'), f('high', 'sql-in-loop')], false)
    expect(c.text).toBe('▲ High +1')
    expect(c.label).toBe('High risk: net-in-request, sql-in-loop')
  })
  it('shows the shape and the letter in narrow mode', () => {
    expect(riskCell([f('low', 'cpu-in-loop')], true).text).toBe('●L')
    expect(riskCell([f('high', 'sql-in-loop'), f('gain', 'cost-removed')], true).text).toBe('▲H')
  })
  it('is empty with no finding', () => {
    expect(riskCell(undefined, false)).toEqual({ text: '', label: 'No risk' })
    expect(riskCell([], true).text).toBe('')
  })
})
