import type { JSX } from 'preact'
import { useEffect, useMemo, useRef, useState } from 'preact/hooks'
import { type Dir, nextCell, squarify } from '../../codemap/layout'
import { litIds } from '../../codemap/marks'
import { ROOT_ID, type TreemapItem } from '../../codemap/sections'
import type { LayoutRect } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { TreemapCell } from './TreemapCell'

// The layout runs again only when the width changes by more than this.
const MIN_RESIZE = 8

const KEYS: Record<string, Dir> = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }

type Props = {
  items: readonly TreemapItem[]
  height: number
  label: string
  // The id of the cell that holds the focus.
  current?: string | undefined
  onPick(item: TreemapItem): void
}

// The cells of the zoom section as a squarified treemap. Each cell is a button with a text label and its marks.
export function Treemap(props: Props): JSX.Element {
  const { items, height, current, onPick } = props
  const { map, marks } = useServices()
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

  const cells = useMemo(() => {
    if (width <= 0 || items.length === 0) return []
    const rects = squarify({ aspect: width / height, items: [...items] })
    return rects.map<LayoutRect>((r) => ({
      id: r.id,
      x: r.x * width,
      y: r.y * height,
      w: r.w * width,
      h: r.h * height,
    }))
  }, [items, width, height])

  const marksOn = marks.on.value && map.indexState.value === 'indexed'
  const only = marks.only.value
  const key = marks.highlight.value
  const level = marks.level.value
  const lit =
    marksOn && key !== undefined && level.state === 'ready'
      ? litIds(level.value, key, map.zoom.value === ROOT_ID)
      : undefined

  const byId = new Map(items.map((it) => [it.id, it]))
  const stop =
    cells.find((c) => c.id === roving)?.id ?? cells.find((c) => c.id === current)?.id ?? cells[0]?.id

  const onKey = (e: KeyboardEvent, item: TreemapItem) => {
    const id = item.id
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      onPick(item)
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
    <div class="mtm" ref={host} style={`--tmh:${height}px`}>
      {/* biome-ignore lint/a11y/useSemanticElements: an SVG element cannot be a <fieldset> */}
      <svg width={width} height={height} role="group" aria-label={props.label}>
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
          if (!item) return null
          const shown = marksOn ? marks.visible(item.marks ?? []) : []
          const isLit = lit?.has(c.id) ?? false
          const dim =
            (only !== undefined && marksOn && !shown.some((m) => m.kind === only)) ||
            (lit !== undefined && !isLit)
          return (
            <TreemapCell
              key={c.id}
              rect={c}
              item={item}
              marks={shown}
              marksOn={marksOn}
              dim={dim}
              lit={isLit}
              current={c.id === current}
              tabbable={c.id === stop}
              onPick={() => onPick(item)}
              onFocus={() => setRoving(c.id)}
              onKey={(e) => onKey(e, item)}
            />
          )
        })}
      </svg>
    </div>
  )
}
