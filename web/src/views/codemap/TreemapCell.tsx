import type { JSX } from 'preact'
import { sectionColor, type TreemapItem } from '../../codemap/sections'
import type { LayoutRect } from '../../codemap/types'

export const GAP = 3
const CHAR_WIDTH = 6.4

type Props = {
  rect: LayoutRect
  item: TreemapItem
  current: boolean
  tabbable: boolean
  onPick(): void
  onFocus(): void
  onKey(e: KeyboardEvent): void
}

// One section. It is a button with a text label. A changed section has a hatch and a "●" in its text, besides the color.
export function TreemapCell(props: Props): JSX.Element {
  const { rect, item, current } = props
  const w = Math.max(0, rect.w - GAP)
  const h = Math.max(0, rect.h - GAP)
  const label = `${item.name}, ${item.value} lines${item.changed > 0 ? `, ${item.changed} changed` : ''}`
  const mark = item.changed > 0 ? ' ●' : ''
  const room = Math.max(1, Math.floor((w - 10) / CHAR_WIDTH) - mark.length)
  const name = item.name.length > room ? `${item.name.slice(0, Math.max(1, room - 1))}…` : item.name
  return (
    // biome-ignore lint/a11y/useSemanticElements: an SVG group cannot be a <button>
    <g
      class={`tmc${current ? ' self' : ''}${item.changed > 0 ? ' ch' : ''}`}
      style={`--h:${sectionColor(item.id)}`}
      data-id={item.id}
      role="button"
      tabIndex={props.tabbable ? 0 : -1}
      aria-label={label}
      aria-current={current ? 'true' : undefined}
      transform={`translate(${rect.x.toFixed(1)} ${rect.y.toFixed(1)})`}
      onClick={props.onPick}
      onFocus={props.onFocus}
      onKeyDown={props.onKey}
    >
      <title>{label}</title>
      <rect class="bg" width={w} height={h} rx="4" />
      {item.changed > 0 && <rect class="hat" width={w} height={h} rx="4" fill="url(#cm-hatch)" />}
      {w > 40 && h > 16 && (
        <text x="5" y="14">
          {name}
          {mark}
        </text>
      )}
    </g>
  )
}
