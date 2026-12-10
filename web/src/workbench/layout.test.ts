import { describe, expect, it } from 'vitest'
import { clampSize, dragSize, keySize, visibleRange } from './layout'

describe('clampSize', () => {
  it.each([
    { name: 'inside', args: [300, 200, 500, 1000, 200], want: 300 },
    { name: 'at min', args: [100, 200, 500, 1000, 200], want: 200 },
    { name: 'at max', args: [900, 200, 500, 1000, 200], want: 500 },
    { name: 'room below max', args: [450, 200, 500, 600, 200], want: 400 },
    { name: 'room below min', args: [450, 200, 500, 300, 200], want: 200 },
  ])('$name', ({ args, want }) => {
    const [px, min, max, total, other] = args as [number, number, number, number, number]
    expect(clampSize(px, min, max, total, other)).toBe(want)
  })
})

describe('dragSize', () => {
  it('adds the delta on the start side', () => expect(dragSize(280, 20, 'start')).toBe(300))
  it('inverts the delta on the end side', () => expect(dragSize(360, 20, 'end')).toBe(340))
})

describe('keySize', () => {
  const lim = { min: 100, max: 500, def: 300 }
  it.each([
    ['ArrowRight', false, 316],
    ['ArrowDown', false, 316],
    ['ArrowLeft', false, 284],
    ['ArrowUp', false, 284],
    ['ArrowRight', true, 364],
    ['ArrowLeft', true, 236],
    ['Home', false, 100],
    ['End', true, 500],
    ['Enter', false, 300],
  ])('%s shift=%s gives %i', (key, shift, want) => {
    expect(keySize(300, key, shift, lim)).toBe(want)
  })
  it('stays in the limits', () => {
    expect(keySize(495, 'ArrowRight', true, lim)).toBe(500)
    expect(keySize(110, 'ArrowLeft', true, lim)).toBe(100)
  })
  it('gives undefined for another key', () => expect(keySize(300, 'a', false, lim)).toBeUndefined())
})

describe('visibleRange', () => {
  it.each([
    { name: 'top', args: [0, 100, 20, 100, 0], want: { start: 0, end: 5 } },
    { name: 'middle', args: [400, 100, 20, 100, 0], want: { start: 20, end: 25 } },
    { name: 'middle, overscan', args: [400, 100, 20, 100, 3], want: { start: 17, end: 28 } },
    { name: 'end', args: [1900, 100, 20, 100, 2], want: { start: 93, end: 100 } },
    { name: 'height 0', args: [400, 0, 20, 100, 2], want: { start: 18, end: 22 } },
    { name: 'count 0', args: [0, 100, 20, 0, 2], want: { start: 0, end: 0 } },
    { name: 'short list', args: [0, 500, 20, 3, 2], want: { start: 0, end: 3 } },
  ])('$name', ({ args, want }) => {
    const [top, height, row, count, over] = args as [number, number, number, number, number]
    expect(visibleRange(top, height, row, count, over)).toEqual(want)
  })
})
