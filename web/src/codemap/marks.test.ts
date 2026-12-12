import { describe, expect, it } from 'vitest'
import {
  cellItems,
  litIds,
  MARK_GROUPS,
  MARK_KINDS,
  markKindOf,
  markLabel,
  matShort,
  mergeCounts,
  PRESETS,
  pillFit,
  presetOf,
  RISKS,
  rootFileCells,
  signOf,
  visibleCounts,
  worstRisk,
} from './marks'
import { ROOT_FILES, ROOT_ID } from './sections'
import type { Finding, MarkCell, MarkCount, MarkKind, MarkState, Marks, Risk } from './types'

function mc(
  kind: MarkKind,
  count: number,
  state: MarkState = 'same',
  over: Partial<MarkCount> = {},
): MarkCount {
  return { kind, count, new: 0, changed: 0, removed: 0, state, ...over }
}

function cell(id: string, kind: 'section' | 'file', lines: number, marks: MarkCount[] = []): MarkCell {
  return { id, kind, name: id, lines, changed: 0, marks }
}

describe('presetOf', () => {
  const table: [boolean, readonly MarkKind[], string][] = [
    [true, PRESETS.cost, 'cost'],
    [true, PRESETS.io, 'io'],
    [true, PRESETS.all, 'all'],
    [true, [], 'none'],
    [true, ['sql', 'conc'], 'custom'],
    [false, PRESETS.cost, 'off'],
  ]
  for (const [on, kinds, want] of table) {
    it(`gives ${want}`, () => {
      expect(presetOf(on, new Set(kinds))).toBe(want)
    })
  }
})

describe('visibleCounts', () => {
  const counts = [mc('sql', 2), mc('file', 0), mc('exe', 0, 'removed', { removed: 1 }), mc('conc', 1, 'new')]
  it('drops kinds that are off and empty counts', () => {
    expect(visibleCounts(counts, new Set(PRESETS.cost), false).map((c) => c.kind)).toEqual(['sql', 'exe'])
  })
  it('keeps only changed counts in change-only mode', () => {
    expect(visibleCounts(counts, new Set(PRESETS.all), true).map((c) => c.kind)).toEqual(['exe', 'conc'])
  })
})

describe('signOf', () => {
  it('gives a sign for each state', () => {
    expect(['new', 'changed', 'removed', 'same'].map((s) => signOf(s as MarkState))).toEqual([
      '+',
      '~',
      '−',
      '',
    ])
  })
})

describe('markKindOf', () => {
  const table: [string, MarkKind | undefined][] = [
    ['db', 'sql'],
    ['disk', 'file'],
    ['in', 'in'],
    ['out', 'out'],
    ['net', 'out'],
    ['proc', 'exe'],
    ['loop', 'loop'],
    ['wait', 'wait'],
    ['conc', 'conc'],
    ['cpu', 'cpu'],
    ['join', 'join'],
    ['scan', 'scan'],
    ['star', 'star'],
    ['sort', 'sort'],
    ['mat', 'mat'],
    ['jinja', 'loop'],
    ['later', undefined],
    ['', undefined],
    ['toString', undefined],
  ]
  for (const [fact, want] of table) {
    it(`maps "${fact}"`, () => {
      expect(markKindOf({ kind: fact, value: '', line: 1, src: '' })).toBe(want)
    })
  }
})

describe('mergeCounts', () => {
  it('adds the counts and gives the strongest state', () => {
    const got = mergeCounts([
      [mc('sql', 1), mc('file', 1, 'changed', { changed: 1 })],
      [mc('sql', 2, 'new', { new: 1 }), mc('exe', 1)],
    ])
    expect(got).toEqual([
      mc('sql', 3, 'new', { new: 1 }),
      mc('file', 1, 'changed', { changed: 1 }),
      mc('exe', 1),
    ])
  })

  it('keeps an unknown kind after the known kinds', () => {
    const got = mergeCounts([[mc('zeta', 1), mc('join', 1)], [mc('sql', 1)]])
    expect(got.map((m) => m.kind)).toEqual(['sql', 'join', 'zeta'])
  })

  it('gives removed when no head mark is left', () => {
    const got = mergeCounts([
      [mc('sql', 0, 'removed', { removed: 1 })],
      [mc('sql', 0, 'removed', { removed: 2 })],
    ])
    expect(got[0]).toMatchObject({ count: 0, removed: 3, state: 'removed' })
  })
})

describe('cellItems', () => {
  const cells = [
    cell('Events', 'section', 90, [mc('sql', 2)]),
    cell('main.go', 'file', 10, [mc('exe', 1)]),
    cell('util.go', 'file', 5, [mc('exe', 1, 'new', { new: 1 })]),
  ]
  it('merges the own files of the root into "Root files"', () => {
    const items = cellItems(cells, true)
    expect(items.map((i) => [i.id, i.name, i.value, i.kind])).toEqual([
      ['Events', 'Events', 90, 'section'],
      [ROOT_ID, `${ROOT_FILES} · 2`, 15, 'files'],
    ])
    expect(items[1]?.marks).toEqual([mc('exe', 2, 'new', { new: 1 })])
  })

  it('gives the file cells of a level', () => {
    const level = [cell('z.go', 'file', 1, []), ...cells]
    expect(rootFileCells(level).map((c) => c.id)).toEqual(['main.go', 'util.go', 'z.go'])
    expect(rootFileCells([cells[0] as MarkCell])).toEqual([])
  })
  it('keeps each file below the root', () => {
    expect(cellItems(cells, false).map((i) => i.kind)).toEqual(['section', 'file', 'file'])
  })
})

describe('litIds', () => {
  const m = {
    cells: [cell('Events', 'section', 1), cell('main.go', 'file', 1)],
    resources: [{ key: 'exe:tar', cells: ['main.go'], files: ['main.go'] }],
  } as unknown as Marks
  it('lights the cells and the root files cell', () => {
    expect([...litIds(m, 'exe:tar', true)].sort()).toEqual(['.', 'main.go'])
    expect(litIds(m, 'none', true).size).toBe(0)
    expect(litIds(m, undefined, true).size).toBe(0)
  })
})

describe('pillFit', () => {
  const marks = [mc('sql', 1, 'new'), mc('file', 1), mc('exe', 1, 'changed'), mc('loop', 1, 'removed')]
  it('gives pills in a wide cell', () => {
    const fit = pillFit(300, 60, marks)
    expect(fit.mode).toBe('pills')
    if (fit.mode !== 'pills') return
    expect(fit.more).toBe(0)
    expect(fit.pills.map((p) => p.text)).toEqual(['+SQL', 'FILE', '~EXE', '−LOOP'])
    expect(fit.pills[1]?.x).toBeGreaterThan(fit.pills[0]?.x ?? 0)
  })
  it('gives fewer pills and a rest in a narrow cell', () => {
    const fit = pillFit(90, 60, marks)
    expect(fit.mode).toBe('pills')
    if (fit.mode !== 'pills') return
    expect(fit.more).toBeGreaterThan(0)
    expect(fit.pills.length + fit.more).toBe(4)
  })
  it('gives a square in a small cell', () => {
    expect(pillFit(30, 20, marks)).toEqual({ mode: 'square', state: 'new' })
  })
  it('gives none without marks', () => {
    expect(pillFit(300, 60, [])).toEqual({ mode: 'none' })
  })
})

describe('markLabel', () => {
  it('gives the upper case of an unknown kind', () => {
    expect(markLabel('join')).toBe('JOIN')
  })
})

describe('query and model kinds', () => {
  it('gives the 5 new kinds a label and a group', () => {
    const got = MARK_KINDS.filter((k) => ['join', 'scan', 'star', 'sort', 'mat'].includes(k.kind)).map(
      (k) => [k.kind, k.label, k.group],
    )
    expect(got).toEqual([
      ['join', 'JOIN', 'query'],
      ['scan', 'SCAN', 'query'],
      ['star', 'STAR', 'query'],
      ['sort', 'SORT', 'query'],
      ['mat', 'MAT', 'model'],
    ])
    expect(MARK_GROUPS.map((g) => g.group)).toEqual(['external', 'repeat', 'cpu', 'query', 'model'])
  })
  it('puts the query kinds and MAT in the cost preset', () => {
    for (const k of ['join', 'scan', 'star', 'sort', 'mat']) expect(PRESETS.cost).toContain(k)
    expect(PRESETS.io).not.toContain('join')
  })
  it('gives the short text of a materialization', () => {
    expect(['incremental', 'ephemeral', 'table', 'view'].map(matShort)).toEqual([
      'incr',
      'eph',
      'table',
      'view',
    ])
  })
})

describe('risks', () => {
  const f = (risk: Risk) => ({ risk }) as Finding
  it('gives the worst risk: high over medium, gain last, and none for an empty list', () => {
    expect(worstRisk([f('medium'), f('high'), f('low')])).toBe('high')
    expect(worstRisk([f('gain'), f('low')])).toBe('low')
    expect(worstRisk([f('gain')])).toBe('gain')
    expect(worstRisk([])).toBeUndefined()
  })
  it('has a glyph, a word and a letter for each risk', () => {
    expect(Object.entries(RISKS).map(([k, r]) => [k, r.glyph, r.word, r.letter])).toEqual([
      ['high', '▲', 'High', 'H'],
      ['medium', '◆', 'Medium', 'M'],
      ['low', '●', 'Low', 'L'],
      ['gain', '○', 'Gain', 'G'],
    ])
  })
})
