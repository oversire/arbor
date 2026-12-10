import { describe, expect, it } from 'vitest'
import { type LangId, langOf } from './languages'

describe('langOf', () => {
  const table: [string, LangId][] = [
    ['a.go', 'go'],
    ['x.tsx', 'tsx'],
    ['x.mts', 'ts'],
    ['x.cjs', 'js'],
    ['P.swift', 'swift'],
    ['run.sh', 'shell'],
    ['c.yml', 'yaml'],
    ['README.md', 'markdown'],
    ['internal/files/Diff.GO', 'go'],
    ['Makefile', 'text'],
    ['dir.d/Makefile', 'text'],
    ['.gitignore', 'text'],
  ]
  it.each(table)('%s gives %s', (path, id) => {
    expect(langOf(path)).toBe(id)
  })
})
