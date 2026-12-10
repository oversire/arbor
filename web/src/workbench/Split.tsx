import type { ComponentChildren, JSX } from 'preact'
import { useRef, useState } from 'preact/hooks'
import { clampSize, dragSize, keySize } from './layout'
import { useServices } from './registry'

type Props = {
  id: string
  axis: 'x' | 'y'
  // The pane that has the fixed size: the first (start) or the second (end).
  side: 'start' | 'end'
  def: number
  min: number
  max: number
  hidden?: boolean
  label?: string
  children: [ComponentChildren, ComponentChildren]
}

const OTHER_MIN = { x: 240, y: 120 }
const FLIP: Record<string, string> = {
  ArrowLeft: 'ArrowRight',
  ArrowRight: 'ArrowLeft',
  ArrowUp: 'ArrowDown',
  ArrowDown: 'ArrowUp',
}

// Two panes and a separator. The separator resizes the fixed pane with the mouse and the keyboard.
export function Split(props: Props): JSX.Element {
  const { store } = useServices()
  const { id, axis, side, def, min, max, hidden = false, label = id, children } = props
  const box = useRef<HTMLDivElement>(null)
  const drag = useRef<{ from: number; size: number } | null>(null)
  const [dragging, setDragging] = useState(false)
  const size = Math.max(min, Math.min(max, store.sizes.value[id] ?? def))

  const coord = (e: { clientX: number; clientY: number }) => (axis === 'x' ? e.clientX : e.clientY)
  const total = () => {
    const r = box.current?.getBoundingClientRect()
    return r ? (axis === 'x' ? r.width : r.height) : Number.POSITIVE_INFINITY
  }

  const onPointerDown = (e: PointerEvent & { currentTarget: HTMLDivElement }) => {
    e.currentTarget.setPointerCapture(e.pointerId)
    drag.current = { from: coord(e), size }
    setDragging(true)
  }
  const onPointerMove = (e: PointerEvent & { currentTarget: HTMLDivElement }) => {
    const d = drag.current
    if (!d) return
    const next = dragSize(d.size, coord(e) - d.from, side)
    store.setSize(id, clampSize(next, min, max, total(), OTHER_MIN[axis]))
  }
  const onPointerEnd = () => {
    drag.current = null
    setDragging(false)
  }
  const onKeyDown = (e: KeyboardEvent & { currentTarget: HTMLDivElement }) => {
    const key = side === 'end' ? (FLIP[e.key] ?? e.key) : e.key
    const next = keySize(size, key, e.shiftKey, { min, max, def })
    if (next === undefined) return
    e.preventDefault()
    store.setSize(id, next)
  }

  const fixedStyle = axis === 'x' ? { width: `${size}px` } : { height: `${size}px` }
  const start = side === 'start'
  return (
    <div ref={box} class="split" data-axis={axis}>
      <div
        class={start ? 'pane fixed' : 'pane grow'}
        style={start ? fixedStyle : {}}
        hidden={start && hidden}
      >
        {children[0]}
      </div>
      {/* biome-ignore lint/a11y/useSemanticElements: a splitter is a focusable separator (WAI-ARIA window splitter) */}
      <div
        class={dragging ? 'sep drag' : 'sep'}
        data-axis={axis}
        role="separator"
        aria-orientation={axis === 'x' ? 'vertical' : 'horizontal'}
        aria-label={`Resize the ${label}`}
        aria-valuenow={size}
        aria-valuemin={min}
        aria-valuemax={max}
        tabIndex={0}
        hidden={hidden}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerEnd}
        onPointerCancel={onPointerEnd}
        onKeyDown={onKeyDown}
        onDblClick={() => store.setSize(id, def)}
      />
      <div
        class={start ? 'pane grow' : 'pane fixed'}
        style={start ? {} : fixedStyle}
        hidden={!start && hidden}
      >
        {children[1]}
      </div>
    </div>
  )
}
