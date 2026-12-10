import type { LayoutInput, LayoutRect } from './types'

// Port of codemap.Squarify (codemap/layout.go). Keep the order of operations: the fixtures compare the rectangles.
// Items with value 0 get no rectangle. The rectangles follow the order of value (high first), then id.
export function squarify(input: LayoutInput): LayoutRect[] {
  const { aspect } = input
  if (!(aspect > 0) || !Number.isFinite(aspect)) throw new RangeError(`aspect ${aspect} must be more than 0`)
  const items = input.items.filter((it) => {
    if (!Number.isFinite(it.value) || it.value < 0) {
      throw new RangeError(`item "${it.id}" has value ${it.value}`)
    }
    return it.value > 0
  })
  items.sort((a, b) => b.value - a.value || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  let total = 0
  for (const it of items) total += it.value
  if (!Number.isFinite(total)) throw new RangeError('the sum of the values overflows')
  if (total === 0) return []
  return new Tiler(aspect, items, total).run()
}

// The state of one layout. The free space is x, y, w, h.
class Tiler {
  private readonly area: number[]
  private x = 0
  private y = 0
  private w: number
  private h = 1
  private readonly rects: LayoutRect[] = []

  constructor(
    private readonly width: number,
    private readonly items: LayoutInput['items'],
    total: number,
  ) {
    this.w = width
    const scale = (width * 1) / total
    this.area = items.map((it) => it.value * scale)
  }

  run(): LayoutRect[] {
    for (let i = 0; i < this.items.length; ) {
      const j = this.rowEnd(i, Math.min(this.w, this.h))
      this.emitRow(i, j)
      i = j
    }
    for (const r of this.rects) {
      r.x /= this.width
      r.w /= this.width
    }
    return this.rects
  }

  // The end of the row that starts at i. A row grows while its worst aspect ratio does not get worse.
  private rowEnd(i: number, side: number): number {
    let sum = this.area[i] ?? 0
    let hi = sum
    let lo = sum
    let cur = worst(sum, hi, lo, side)
    let j = i + 1
    while (j < this.area.length) {
      const a = this.area[j] ?? 0
      const next = worst(sum + a, Math.max(hi, a), Math.min(lo, a), side)
      if (next > cur) break
      sum += a
      hi = Math.max(hi, a)
      lo = Math.min(lo, a)
      cur = next
      j++
    }
    return j
  }

  // Places the items i..j-1 along the short side of the free space.
  private emitRow(i: number, j: number): void {
    let s = 0
    for (let k = i; k < j; k++) s += this.area[k] ?? 0
    if (this.w >= this.h) {
      const cw = s / this.h
      let cy = this.y
      for (let k = i; k < j; k++) {
        const rh = (this.area[k] ?? 0) / cw
        this.rects.push({ id: this.items[k]?.id ?? '', x: this.x, y: cy, w: cw, h: rh })
        cy += rh
      }
      this.x += cw
      this.w = Math.max(0, this.w - cw)
      return
    }
    const rh = s / this.w
    let cx = this.x
    for (let k = i; k < j; k++) {
      const cw = (this.area[k] ?? 0) / rh
      this.rects.push({ id: this.items[k]?.id ?? '', x: cx, y: this.y, w: cw, h: rh })
      cx += cw
    }
    this.y += rh
    this.h = Math.max(0, this.h - rh)
  }
}

// The worst aspect ratio of a row: max(side² · hi / sum², sum² / (side² · lo)).
function worst(sum: number, hi: number, lo: number, side: number): number {
  return Math.max((side * side * hi) / (sum * sum), (sum * sum) / (side * side * lo))
}

export type Dir = 'left' | 'right' | 'up' | 'down'

// The index of the rectangle that is nearest to rects[from] in the direction, or from when there is none.
export function nextCell(rects: readonly LayoutRect[], from: number, dir: Dir): number {
  const a = rects[from]
  if (!a) return from
  const cx = a.x + a.w / 2
  const cy = a.y + a.h / 2
  const horizontal = dir === 'left' || dir === 'right'
  let best = from
  let bestCost = Number.POSITIVE_INFINITY
  rects.forEach((r, i) => {
    const dx = r.x + r.w / 2 - cx
    const dy = r.y + r.h / 2 - cy
    const along = horizontal ? (dir === 'right' ? dx : -dx) : dir === 'down' ? dy : -dy
    if (i === from || along <= 1e-9) return
    const cost = along + 2 * Math.abs(horizontal ? dy : dx)
    if (cost < bestCost) {
      best = i
      bestCost = cost
    }
  })
  return best
}
