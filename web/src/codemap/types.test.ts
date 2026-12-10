import { describe, expect, it } from 'vitest'
import { DecodeError, decodeImpact, decodeOutline, decodeShow } from './types'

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

const groups = [
  ['show', shows, decodeShow],
  ['outline', outlines, decodeOutline],
  ['impact', impacts, decodeImpact],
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
      it(`rejects schema 2 in ${kind}/${file}`, () => {
        expect(() => decode({ ...(fx as object), schema: 2 })).toThrow(DecodeError)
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

  it('rejects what is not an object', () => {
    expect(() => decodeImpact(null)).toThrow(DecodeError)
    expect(() => decodeOutline([])).toThrow(DecodeError)
  })
})
