import { describe, expect, it } from 'vitest'
import { OPS } from '../api/ops.gen'
import type { Command, Services } from '../workbench/registry'
import { coreCommands, formatKeys, matchKeys, rank, rankCommands } from './commands'

const ev = (
  o: Partial<Record<'key' | 'code' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey', string | boolean>>,
) =>
  ({
    key: '',
    code: '',
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    ...o,
  }) as Parameters<typeof matchKeys>[0]

describe('matchKeys', () => {
  it('matches Mod+K with Meta on a Mac', () => {
    expect(matchKeys(ev({ key: 'k', metaKey: true }), 'Mod+K', true)).toBe(true)
    expect(matchKeys(ev({ key: 'k', ctrlKey: true }), 'Mod+K', true)).toBe(false)
  })
  it('matches Mod+K with Ctrl on Linux', () => {
    expect(matchKeys(ev({ key: 'k', ctrlKey: true }), 'Mod+K', false)).toBe(true)
    expect(matchKeys(ev({ key: 'k', metaKey: true }), 'Mod+K', false)).toBe(false)
  })
  it('needs the exact modifiers', () => {
    expect(matchKeys(ev({ key: 'k' }), 'Mod+K', false)).toBe(false)
    expect(matchKeys(ev({ key: 'b', ctrlKey: true, altKey: true }), 'Mod+B', false)).toBe(false)
    expect(matchKeys(ev({ key: 'b', ctrlKey: true, altKey: true }), 'Mod+Alt+B', false)).toBe(true)
    expect(matchKeys(ev({ key: 'K', shiftKey: true }), 'K', false)).toBe(false)
  })
  it('matches a punctuation key and the physical key with Alt', () => {
    expect(matchKeys(ev({ key: '?', shiftKey: true }), '?', true)).toBe(true)
    expect(matchKeys(ev({ key: '‘', code: 'BracketRight', altKey: true }), 'Alt+]', true)).toBe(true)
    expect(matchKeys(ev({ key: 'Σ', code: 'KeyW', altKey: true }), 'Alt+W', true)).toBe(true)
  })
})

describe('formatKeys', () => {
  it('writes the keys of the platform', () => {
    expect(formatKeys('Mod+Alt+B', true)).toBe('⌘⌥B')
    expect(formatKeys('Mod+K', false)).toBe('Ctrl+K')
    expect(formatKeys('?', false)).toBe('?')
  })
})

describe('rankCommands', () => {
  const cmd = (title: string): Command => ({ id: title, title, run: () => undefined })
  it('puts a prefix match, then a word match, then a substring match', () => {
    const list = [
      cmd('Close the tab'),
      cmd('Explorer: show the folder'),
      cmd('Show or hide the side bar'),
      cmd('Go to file'),
    ]
    expect(rankCommands('sh', list).map((c) => c.title)).toEqual([
      'Show or hide the side bar',
      'Explorer: show the folder',
    ])
    expect(rankCommands('tab', list).map((c) => c.title)).toEqual(['Close the tab'])
    expect(rankCommands('', list)).toHaveLength(4)
    expect(rankCommands('zzz', list)).toEqual([])
  })
  it('ranks a file with the base name first', () => {
    expect(rank('main', ['cmd/arbor/main.go', 'domain/x.go', 'main_test.go'], (s) => s)).toEqual([
      'main_test.go',
      'cmd/arbor/main.go',
      'domain/x.go',
    ])
  })
})

describe('coreCommands', () => {
  const sv = {} as Services
  const list = coreCommands(sv)
  it('names an op that exists', () => {
    const names = new Set<string>(OPS.map((o) => o.name))
    for (const c of list) if (c.op) expect(names.has(c.op), c.id).toBe(true)
  })
  it('has unique ids and keys', () => {
    expect(new Set(list.map((c) => c.id)).size).toBe(list.length)
    const keys = list.flatMap((c) => (c.keys ? [c.keys] : []))
    expect(new Set(keys).size).toBe(keys.length)
  })
})
