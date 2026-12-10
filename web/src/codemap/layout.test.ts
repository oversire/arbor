import { describe, expect, it } from 'vitest'
import { nextCell, squarify } from './layout'
import type { LayoutInput, LayoutRect } from './types'

type Fixture = { name: string; input: LayoutInput; want: { rects: LayoutRect[] } }

const fixtures = import.meta.glob<Fixture>('../../../codemap/testdata/fixtures/layout/*.json', {
  eager: true,
  import: 'default',
})

describe('squarify', () => {
  it('has the Go fixtures', () => {
    expect(Object.keys(fixtures).length).toBeGreaterThanOrEqual(7)
  })

  for (const [file, fx] of Object.entries(fixtures)) {
    it(`matches the Go fixture ${file.split('/').pop()}`, () => {
      const got = squarify(fx.input)
      expect(got.map((r) => r.id)).toEqual(fx.want.rects.map((r) => r.id))
      fx.want.rects.forEach((want, i) => {
        const r = got[i]
        for (const k of ['x', 'y', 'w', 'h'] as const) {
          expect(Math.abs((r?.[k] ?? Number.NaN) - want[k]), `${fx.name}: ${want.id}.${k}`).toBeLessThan(1e-9)
        }
      })
    })
  }

  it('gives no rectangle for no item or only zeros', () => {
    expect(squarify({ aspect: 2, items: [] })).toEqual([])
    expect(
      squarify({
        aspect: 2,
        items: [
          { id: 'a', value: 0 },
          { id: 'b', value: 0 },
        ],
      }),
    ).toEqual([])
  })

  it('throws on a bad aspect or a bad value', () => {
    const items = [{ id: 'a', value: 1 }]
    expect(() => squarify({ aspect: 0, items })).toThrow(RangeError)
    expect(() => squarify({ aspect: -1, items })).toThrow(RangeError)
    expect(() => squarify({ aspect: Number.NaN, items })).toThrow(RangeError)
    expect(() => squarify({ aspect: Number.POSITIVE_INFINITY, items })).toThrow(RangeError)
    expect(() => squarify({ aspect: 1, items: [{ id: 'a', value: -1 }] })).toThrow(RangeError)
    expect(() => squarify({ aspect: 1, items: [{ id: 'a', value: Number.NaN }] })).toThrow(RangeError)
  })

  it('fills the whole area', () => {
    const items = [5, 3, 3, 2, 1, 1, 1].map((value, i) => ({ id: `s${i}`, value }))
    const rects = squarify({ aspect: 3.2, items })
    const area = rects.reduce((sum, r) => sum + r.w * r.h, 0)
    expect(area).toBeCloseTo(1, 9)
  })
})

describe('nextCell', () => {
  const rects: LayoutRect[] = [
    { id: 'a', x: 0, y: 0, w: 50, h: 100 },
    { id: 'b', x: 50, y: 0, w: 50, h: 50 },
    { id: 'c', x: 50, y: 50, w: 50, h: 50 },
  ]

  it('moves to the nearest cell in the direction', () => {
    expect(nextCell(rects, 0, 'right')).toBe(1)
    expect(nextCell(rects, 1, 'down')).toBe(2)
    expect(nextCell(rects, 2, 'up')).toBe(1)
    expect(nextCell(rects, 2, 'left')).toBe(0)
  })

  it('stays when there is no cell in the direction', () => {
    expect(nextCell(rects, 0, 'left')).toBe(0)
    expect(nextCell(rects, 1, 'up')).toBe(1)
    expect(nextCell(rects, 9, 'up')).toBe(9)
  })
})
