import type { JSX } from 'preact'
import { useEffect, useMemo, useRef, useState } from 'preact/hooks'
import { type Dir, nextCell, squarify } from '../../codemap/layout'
import { treemapItems } from '../../codemap/sections'
import type { LayoutRect, ShowSection } from '../../codemap/types'
import { TreemapCell } from './TreemapCell'

const HEIGHT = 104
// The layout runs again only when the width changes by more than this.
const MIN_RESIZE = 8

const KEYS: Record<string, Dir> = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }

type Props = {
  sections: readonly ShowSection[]
  // The id of the cell that holds the focus.
  current?: string | undefined
  onPick(id: string): void
}

// The sections below the root as a squarified treemap. Each cell is a button with a text label.
export function Treemap(props: Props): JSX.Element {
  const { sections, current, onPick } = props
  const host = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [roving, setRoving] = useState<string | undefined>(undefined)

  useEffect(() => {
    const el = host.current
    if (!el) return
    let last = el.clientWidth
    setWidth(last)
    const watch = new ResizeObserver(() => {
      const w = el.clientWidth
      if (Math.abs(w - last) <= MIN_RESIZE) return
      last = w
      setWidth(w)
    })
    watch.observe(el)
    return () => watch.disconnect()
  }, [])

  const items = useMemo(() => treemapItems(sections), [sections])
  const cells = useMemo(() => {
    if (width <= 0 || items.length === 0) return []
    const rects = squarify({ aspect: width / HEIGHT, items })
    return rects.map<LayoutRect>((r) => ({
      id: r.id,
      x: r.x * width,
      y: r.y * HEIGHT,
      w: r.w * width,
      h: r.h * HEIGHT,
    }))
  }, [items, width])

  const byId = new Map(items.map((it) => [it.id, it]))
  const stop =
    cells.find((c) => c.id === roving)?.id ?? cells.find((c) => c.id === current)?.id ?? cells[0]?.id

  const onKey = (e: KeyboardEvent, id: string) => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      onPick(id)
      return
    }
    const dir = KEYS[e.key]
    if (!dir) return
    e.preventDefault()
    const to =
      cells[
        nextCell(
          cells,
          cells.findIndex((c) => c.id === id),
          dir,
        )
      ]
    if (!to) return
    setRoving(to.id)
    host.current?.querySelector<SVGGElement>(`[data-id="${CSS.escape(to.id)}"]`)?.focus()
  }

  return (
    <div class="mtm" ref={host}>
      {/* biome-ignore lint/a11y/useSemanticElements: an SVG element cannot be a <fieldset> */}
      <svg width={width} height={HEIGHT} role="group" aria-label="Sections, sized by lines">
        <defs>
          <pattern
            id="cm-hatch"
            width="6"
            height="6"
            patternUnits="userSpaceOnUse"
            patternTransform="rotate(45)"
          >
            <line x1="0" y1="0" x2="0" y2="6" class="hatch" />
          </pattern>
        </defs>
        {cells.map((c) => {
          const item = byId.get(c.id)
          return item ? (
            <TreemapCell
              key={c.id}
              rect={c}
              item={item}
              current={c.id === current}
              tabbable={c.id === stop}
              onPick={() => onPick(c.id)}
              onFocus={() => setRoving(c.id)}
              onKey={(e) => onKey(e, c.id)}
            />
          ) : null
        })}
      </svg>
    </div>
  )
}
