import type { JSX } from 'preact'
import { markLabel, pillFit } from '../../codemap/marks'
import { sectionColor, type TreemapItem } from '../../codemap/sections'
import type { LayoutRect, MarkCount } from '../../codemap/types'

export const GAP = 3
const CHAR_WIDTH = 6.4
const PILL_Y = 19
const PILL_H = 13
const SQUARE = 7

type Props = {
  rect: LayoutRect
  item: TreemapItem
  // The visible marks of the cell.
  marks: readonly MarkCount[]
  marksOn: boolean
  dim: boolean
  lit: boolean
  current: boolean
  tabbable: boolean
  onPick(): void
  onFocus(): void
  onKey(e: KeyboardEvent): void
}

function classOf(p: Props): string {
  let c = 'tmc'
  if (p.item.kind === 'files') c += ' files'
  if (p.current) c += ' self'
  if (p.item.changed > 0) c += ' ch'
  if (p.marksOn && p.marks.length === 0) c += ' nm'
  if (p.dim) c += ' dim'
  if (p.lit) c += ' hl'
  return c
}

// The marks of a cell: one row of pills with sign and kind, or one small square.
function pills(w: number, h: number, marks: readonly MarkCount[]): JSX.Element | null {
  const fit = pillFit(w, h, marks)
  if (fit.mode === 'none') return null
  if (fit.mode === 'square') {
    return (
      <g class={`pill s-${fit.state}`}>
        <rect x={w - SQUARE - 4} y="4" width={SQUARE} height={SQUARE} />
      </g>
    )
  }
  const end = fit.pills.reduce((x, p) => Math.max(x, p.x + p.w), 0)
  return (
    <>
      {fit.pills.map((p) => (
        <g key={p.kind} class={`pill s-${p.state}`} transform={`translate(${p.x.toFixed(1)} ${PILL_Y})`}>
          <rect width={p.w} height={PILL_H} rx="3" />
          <text x="4" y="10">
            {p.text}
          </text>
        </g>
      ))}
      {fit.more > 0 && (
        <text class="more" x={end + 3} y={PILL_Y + 10}>
          …{fit.more}
        </text>
      )}
    </>
  )
}

// One cell. It is a button with a text label. A changed cell has a hatch and a "●" in its text, besides the color.
export function TreemapCell(props: Props): JSX.Element {
  const { rect, item, current, marks } = props
  const w = Math.max(0, rect.w - GAP)
  const h = Math.max(0, rect.h - GAP)
  const said = marks.map((m) => `${markLabel(m.kind)} ${m.state}`).join(', ')
  const label = `${item.name}, ${item.value} lines${item.changed > 0 ? `, ${item.changed} changed` : ''}${said ? `, marks: ${said}` : ''}`
  const mark = item.changed > 0 ? ' ●' : ''
  const room = Math.max(1, Math.floor((w - 10) / CHAR_WIDTH) - mark.length)
  const name = item.name.length > room ? `${item.name.slice(0, Math.max(1, room - 1))}…` : item.name
  return (
    // biome-ignore lint/a11y/useSemanticElements: an SVG group cannot be a <button>
    <g
      class={classOf(props)}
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
      {props.marksOn && pills(w, h, marks)}
    </g>
  )
}
