import { describe, expect, it } from 'vitest'
import { DecodeError, decodeImpact, decodeMarks, decodeOutline, decodeScanReport, decodeShow } from './types'

const glob = (m: Record<string, unknown>) =>
  Object.entries(m).map(([f, v]) => [f.split('/').pop() ?? f, v] as const)

const shows = glob(
  import.meta.glob('../../../codemap/testdata/fixtures/show/*.json', { eager: true, import: 'default' }),
)
const outlines = glob(
  import.meta.glob('../../../codemap/testdata/fixtures/outline/*.json', { eager: true, import: 'default' }),
)
const impacts = glob(
  import.meta.glob('../../../codemap/testdata/fixtures/impact/*.json', { eager: true, import: 'default' }),
)

const marks = glob(
  import.meta.glob('../../../codemap/testdata/fixtures/marks/*.json', { eager: true, import: 'default' }),
)

const scans = glob(
  import.meta.glob('../../../codemap/testdata/fixtures/scan/*.json', { eager: true, import: 'default' }),
)

const groups = [
  ['show', shows, decodeShow],
  ['outline', outlines, decodeOutline],
  ['impact', impacts, decodeImpact],
  ['marks', marks, decodeMarks],
  ['scan', scans, decodeScanReport],
] as const

describe('decode', () => {
  for (const [kind, list, decode] of groups) {
    it(`has ${kind} fixtures`, () => {
      expect(list.length).toBeGreaterThan(0)
    })
    for (const [file, fx] of list) {
      it(`decodes ${kind}/${file}`, () => {
        expect(() => decode(fx)).not.toThrow()
      })
      it(`rejects schema 3 in ${kind}/${file}`, () => {
        expect(() => decode({ ...(fx as object), schema: 3 })).toThrow(DecodeError)
      })
      it(`rejects schema 1 in ${kind}/${file}`, () => {
        expect(() => decode({ ...(fx as object), schema: 1 })).toThrow(DecodeError)
      })
      it(`accepts an extra field in ${kind}/${file}`, () => {
        expect(() => decode({ ...(fx as object), later: { a: 1 } })).not.toThrow()
      })
    }
  }

  it('names the JSON path of the fault', () => {
    const fx = structuredClone(shows[0]?.[1]) as { sections: { lines: unknown }[] }
    const bad = fx.sections[1]
    if (bad) bad.lines = 'many'
    expect(() => decodeShow(fx)).toThrow(/\$\.sections\[1\]\.lines/)
  })

  it('names a missing field', () => {
    const { worktree: _drop, ...rest } = structuredClone(shows[0]?.[1]) as Record<string, unknown>
    expect(() => decodeShow(rest)).toThrow(/\$\.worktree: is required/)
  })

  it('rejects a fact with in_loop that is not a boolean', () => {
    const fx = structuredClone(shows[0]?.[1]) as { symbols: { facts?: Record<string, unknown>[] }[] }
    const sym = fx.symbols.find((s) => s.facts?.length)
    const first = sym?.facts?.[0]
    if (first) first.in_loop = 'yes'
    expect(sym).toBeDefined()
    expect(() => decodeShow(fx)).toThrow(DecodeError)
  })

  it('decodes a fact with cols and an indexer with analyzer', () => {
    const fx = structuredClone(shows[0]?.[1]) as {
      indexers: Record<string, unknown>[]
      symbols: { facts?: Record<string, unknown>[] }[]
    }
    const first = fx.symbols.find((s) => s.facts?.length)?.facts?.[0]
    const indexer = fx.indexers[0]
    if (first) first.cols = ['orders.user_id', 'users.id']
    if (indexer) indexer.analyzer = 'polyglot/0.14.5+lite.1'
    expect(first && indexer).toBeDefined()
    expect((decodeShow(fx).symbols ?? []).flatMap((s) => s.facts ?? [])[0]?.cols).toEqual([
      'orders.user_id',
      'users.id',
    ])
    if (first) first.cols = 'users.id'
    expect(() => decodeShow(fx)).toThrow(DecodeError)
  })

  it('decodes a mark kind that it does not know', () => {
    const fx = structuredClone(marks[0]?.[1]) as { kinds: { kind: string }[] }
    const first = fx.kinds[0]
    if (first) first.kind = 'join'
    expect(first).toBeDefined()
    expect(() => decodeMarks(fx)).not.toThrow()
  })

  it('decodes a row via that it does not know', () => {
    const fx = structuredClone(outlines.find(([, o]) => (o as { rows: unknown[] }).rows.length)?.[1]) as {
      rows: { via?: string }[]
    }
    const first = fx.rows[0]
    if (first) first.via = 'join'
    expect(first).toBeDefined()
    expect(() => decodeOutline(fx)).not.toThrow()
  })

  it('rejects what is not an object', () => {
    expect(() => decodeImpact(null)).toThrow(DecodeError)
    expect(() => decodeOutline([])).toThrow(DecodeError)
  })
})

describe('outline costs', () => {
  const costs = outlines.find(([f]) => f === 'costs.json')?.[1] as { rows: { below?: unknown[] }[] }
  it('has the costs and entries fixtures', () => {
    expect(outlines.map(([f]) => f)).toEqual(expect.arrayContaining(['costs.json', 'entries.json']))
  })
  it('rejects a below item with a bad state', () => {
    const fx = structuredClone(costs)
    const at = fx.rows.findIndex((r) => (r.below?.length ?? 0) > 0)
    expect(at).toBeGreaterThanOrEqual(0)
    ;(fx.rows[at] as { below: unknown[] }).below = [{ kind: 'sql', count: 1, state: 'odd' }]
    expect(() => decodeOutline(fx)).toThrow(DecodeError)
  })
})

describe('scan report', () => {
  it('rejects a finding with an unknown risk', () => {
    const fx = structuredClone(scans.find(([f]) => f === 'diff.json')?.[1]) as {
      findings: { risk: string }[]
    }
    const first = fx.findings[0]
    expect(first).toBeDefined()
    if (first) first.risk = 'severe'
    expect(() => decodeScanReport(fx)).toThrow(/\$\.findings\[0\]\.risk/)
  })
  it('rejects a bad mode and a summary with no shown', () => {
    const fx = structuredClone(scans[0]?.[1]) as { mode: string; summary: Record<string, unknown> }
    expect(() => decodeScanReport({ ...fx, mode: 'full' })).toThrow(DecodeError)
    const { shown: _drop, ...summary } = fx.summary
    expect(() => decodeScanReport({ ...fx, summary })).toThrow(/\$\.summary\.shown/)
  })
})
