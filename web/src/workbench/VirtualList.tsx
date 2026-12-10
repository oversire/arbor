import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { visibleRange } from './layout'

type Props<T> = {
  items: T[]
  rowHeight: number
  overscan?: number
  // id is the DOM id of the row. The row must set it on its element with the item role.
  render(item: T, index: number, id: string): JSX.Element
  label: string
  active?: number
  onKey?(e: KeyboardEvent, index: number): void
}

const FALLBACK_HEIGHT = 400

// Draws only the rows in view. The scroll box is focusable and keeps the active row in view.
export function VirtualList<T>(props: Props<T>): JSX.Element {
  const { items, rowHeight, overscan = 6, render, label, active = -1, onKey } = props
  const box = useRef<HTMLDivElement>(null)
  const uid = useRef(Math.random().toString(36).slice(2, 8))
  const [top, setTop] = useState(0)
  const [height, setHeight] = useState(FALLBACK_HEIGHT)

  useEffect(() => {
    const el = box.current
    if (!el) return
    const measure = () => setHeight(el.clientHeight || FALLBACK_HEIGHT)
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  useEffect(() => {
    const el = box.current
    if (!el || active < 0) return
    const from = active * rowHeight
    if (from < el.scrollTop) el.scrollTop = from
    else if (from + rowHeight > el.scrollTop + el.clientHeight)
      el.scrollTop = from + rowHeight - el.clientHeight
  }, [active, rowHeight])

  const { start, end } = visibleRange(top, height, rowHeight, items.length, overscan)
  const rowId = (i: number) => `${uid.current}-${i}`
  return (
    <div
      ref={box}
      class="vlist"
      role="tree"
      aria-label={label}
      aria-activedescendant={active >= 0 ? rowId(active) : undefined}
      tabIndex={0}
      onScroll={(e) => setTop(e.currentTarget.scrollTop)}
      onKeyDown={(e) => onKey?.(e, active)}
    >
      <div class="vspace" style={{ height: `${items.length * rowHeight}px` }}>
        {items.slice(start, end).map((item, n) => {
          const i = start + n
          return (
            <div
              key={i}
              class="vrow"
              role="none"
              style={{ top: `${i * rowHeight}px`, height: `${rowHeight}px` }}
            >
              {render(item, i, rowId(i))}
            </div>
          )
        })}
      </div>
    </div>
  )
}
