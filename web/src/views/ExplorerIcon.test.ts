import { describe, expect, it } from 'vitest'
import { fileIcon, iconKindOf } from './ExplorerIcon'
import type { ExNode } from './explorerModel'

const node = (kind: ExNode['kind'], name: string): ExNode => ({
  key: name,
  kind,
  name,
  base: 'root',
  path: name,
  changed: 0,
  expandable: kind === 'dir',
})

describe('fileIcon', () => {
  it.each([
    ['config.toml', 'config'],
    ['auth.json', 'config'],
    ['settings.yaml', 'config'],
    ['app.sqlite', 'data'],
    ['export.csv', 'data'],
    ['README.md', 'doc'],
    ['notes.txt', 'doc'],
    ['main.go', 'code'],
    ['store.ts', 'code'],
    ['App.swift', 'code'],
    ['script.py', 'code'],
    ['.sqlite-maintenance.lock', 'lock'],
    ['.personality_migration', 'file'],
    ['config.toml.backup', 'file'],
    ['config.toml.bak-20260210-163142', 'file'],
  ])('%s gives %s', (name, want) => {
    expect(fileIcon(name)).toBe(want)
  })
})

describe('iconKindOf', () => {
  it('gives folder icons for a dir, closed and open', () => {
    expect(iconKindOf(node('dir', 'cache'), false)).toBe('folder')
    expect(iconKindOf(node('dir', 'cache'), true)).toBe('folder-open')
  })

  it('gives an icon for each special node kind', () => {
    expect(iconKindOf(node('repo', 'arbor'))).toBe('repo')
    expect(iconKindOf(node('group', 't1'))).toBe('group')
    expect(iconKindOf(node('worktree', 't1/arbor'))).toBe('worktree')
    expect(iconKindOf(node('branch', 'main'))).toBe('branch')
    expect(iconKindOf(node('symlink', 'link'))).toBe('symlink')
  })
})
