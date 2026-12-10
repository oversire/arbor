// Pure layout math for the splits and the virtual list.

export const STEP = 16
export const STEP_SHIFT = 64

// Keeps a size between min and max, and keeps room for the other pane. min wins when the room is too small.
export function clampSize(px: number, min: number, max: number, total: number, otherMin: number): number {
  return Math.max(min, Math.min(px, max, total - otherMin))
}

// The pane on the end side grows when the pointer moves to the start, so it inverts the delta.
export function dragSize(start: number, delta: number, side: 'start' | 'end'): number {
  return side === 'start' ? start + delta : start - delta
}

// Gives the new size for a key on a separator, or undefined for a key that does nothing.
// The arrows that move to the end (right, down) grow the size. Home gives min, End gives max, Enter gives def.
export function keySize(
  px: number,
  key: string,
  shift: boolean,
  lim: { min: number; max: number; def: number },
): number | undefined {
  const step = shift ? STEP_SHIFT : STEP
  let next: number
  switch (key) {
    case 'ArrowRight':
    case 'ArrowDown':
      next = px + step
      break
    case 'ArrowLeft':
    case 'ArrowUp':
      next = px - step
      break
    case 'Home':
      next = lim.min
      break
    case 'End':
      next = lim.max
      break
    case 'Enter':
      next = lim.def
      break
    default:
      return undefined
  }
  return Math.max(lim.min, Math.min(lim.max, next))
}

export function visibleRange(
  scrollTop: number,
  height: number,
  rowHeight: number,
  count: number,
  overscan: number,
): { start: number; end: number } {
  if (count <= 0 || rowHeight <= 0) return { start: 0, end: 0 }
  const first = Math.floor(Math.max(0, scrollTop) / rowHeight)
  const last = Math.ceil((Math.max(0, scrollTop) + Math.max(0, height)) / rowHeight)
  const start = Math.min(count, Math.max(0, first - overscan))
  return { start, end: Math.min(count, Math.max(start, last + overscan)) }
}
