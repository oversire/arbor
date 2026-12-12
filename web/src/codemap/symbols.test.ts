import { describe, expect, it } from 'vitest'
import { displayName, languageOf, qualifierOf, shortId, symbolAt } from './symbols'
import type { CodeSymbol } from './types'

function sym(id: string, from: number, to: number): CodeSymbol {
  return {
    id,
    kind: 'func',
    name: id,
    file: 'a.go',
    lines: [from, to],
    signature: '',
    section: '.',
    exported: true,
    hash: 'h',
  }
}

describe('symbolAt', () => {
  const list = [sym('Outer', 10, 40), sym('Inner', 20, 25), sym('Later', 50, 60)]

  it('finds a symbol on its first and its last line', () => {
    expect(symbolAt(list, 50)?.id).toBe('Later')
    expect(symbolAt(list, 60)?.id).toBe('Later')
  })

  it('gives undefined outside every range', () => {
    expect(symbolAt(list, 9)).toBeUndefined()
    expect(symbolAt(list, 45)).toBeUndefined()
    expect(symbolAt([], 1)).toBeUndefined()
  })

  it('prefers the smallest range', () => {
    expect(symbolAt(list, 22)?.id).toBe('Inner')
    expect(symbolAt(list, 30)?.id).toBe('Outer')
  })
})

describe('names', () => {
  it('gives Recv.Name for a method and Name for a function', () => {
    expect(displayName({ name: 'Run', recv: 'Retention' })).toBe('Retention.Run')
    expect(displayName({ name: 'Sweep' })).toBe('Sweep')
  })

  it('cuts the directory from an id', () => {
    expect(shortId('events#Retention.Run')).toBe('Retention.Run')
    expect(shortId('internal/ops#Run')).toBe('Run')
  })

  it('names the language of a path', () => {
    expect(languageOf('a/b.tsx')).toBe('TypeScript')
    expect(languageOf('Makefile')).toBe('code')
  })
})

describe('qualifierOf', () => {
  it('gives the last segment of the id before the name', () => {
    expect(qualifierOf('api#Server.CreateOrder', 'Server.CreateOrder')).toBe('api.')
    expect(qualifierOf('internal/ops#mapper.outline', 'mapper.outline')).toBe('ops.')
    expect(qualifierOf('web/src/a.ts#f', 'f')).toBe('a.')
  })
  it('gives nothing for a dbt model and for an id with no #', () => {
    expect(qualifierOf('models/marts/orders.sql#orders', 'orders')).toBe('')
    expect(qualifierOf('orders', 'orders')).toBe('')
    expect(qualifierOf('.#main', 'main')).toBe('')
  })
})
