import { describe, expect, it } from 'vitest'
import {
  childOn,
  folderSection,
  ROOT_FILES,
  SECTION_COLORS,
  sectionColor,
  sectionPath,
  topSection,
  treemapItems,
} from './sections'
import type { ShowSection } from './types'

function sec(id: string, parent: string, lines: number, changed = 0): ShowSection {
  return { id, parent, name: id.split('/').pop() ?? id, files: 1, lines, symbols: 0, changed }
}

const sections = [
  sec('.', '', 100),
  sec('cmd', '.', 30, 2),
  sec('internal', '.', 50),
  sec('internal/ops', 'internal', 40),
]

describe('treemapItems', () => {
  it('takes the children of the root and the root files', () => {
    const items = treemapItems(sections)
    expect(items.map((i) => [i.id, i.value])).toEqual([
      ['cmd', 30],
      ['internal', 50],
      ['.', 20],
    ])
    expect(items[2]?.name).toBe(ROOT_FILES)
    expect(items[0]?.changed).toBe(2)
  })

  it('has no root files item when the children hold all lines', () => {
    expect(treemapItems([sec('.', '', 10), sec('a', '.', 10)]).map((i) => i.id)).toEqual(['a'])
  })

  it('gives nothing without a root', () => {
    expect(treemapItems([])).toEqual([])
  })
})

describe('sections', () => {
  it('finds the cell of a nested section', () => {
    expect(topSection(sections, 'internal/ops')).toBe('internal')
    expect(topSection(sections, 'cmd')).toBe('cmd')
    expect(topSection(sections, '.')).toBe('.')
    expect(topSection(sections, 'none')).toBeUndefined()
    expect(topSection(sections, undefined)).toBeUndefined()
  })

  it('finds the child of a zoom section on the path to a section', () => {
    expect(childOn(sections, 'internal', 'internal/ops')).toBe('internal/ops')
    expect(childOn(sections, '.', 'internal/ops')).toBe('internal')
    expect(childOn(sections, 'internal', 'internal')).toBe('internal')
    expect(childOn(sections, 'internal', 'cmd')).toBeUndefined()
    expect(childOn(sections, 'internal', undefined)).toBeUndefined()
  })

  it('gives the path from the root to a section', () => {
    expect(sectionPath(sections, 'internal/ops').map((s) => s.id)).toEqual(['.', 'internal', 'internal/ops'])
    expect(sectionPath(sections, '.').map((s) => s.id)).toEqual(['.'])
    expect(sectionPath(sections, 'none')).toEqual([])
  })

  it('finds the folder section of a file', () => {
    expect(folderSection(sections, 'internal/ops/map.go')).toBe('internal/ops')
    expect(folderSection(sections, 'README.md')).toBe('.')
    expect(folderSection(sections, 'x/y.go')).toBeUndefined()
  })

  it('keeps the color of an id', () => {
    expect(sectionColor('internal')).toBe(sectionColor('internal'))
    expect(SECTION_COLORS).toContain(sectionColor('cmd'))
    const used = new Set(['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'].map(sectionColor))
    expect(used.size).toBeGreaterThan(2)
  })
})
