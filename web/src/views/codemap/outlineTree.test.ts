import { describe, expect, it } from 'vitest'
import type { OutlineRow } from '../../codemap/types'
import { tagsOf, treeRows } from './outlineTree'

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
    expect(treeRows(rows, new Map(), new Map(), 'up:').map((r) => r.key)[0]).toBe('up:a')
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
