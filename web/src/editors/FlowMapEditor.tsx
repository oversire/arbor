import type { JSX } from 'preact'
import { useEffect, useMemo, useRef, useState } from 'preact/hooks'
import { type FlowCard, type FlowLayout, flowLayout } from '../codemap/flow'
import { markLabel, signOf } from '../codemap/marks'
import type { MarkState } from '../codemap/types'
import type { Target } from '../state/store'
import { waiting } from '../views/codemap/MapBody'
import { type EditorKind, useServices } from '../workbench/registry'

const MIN_RESIZE = 8

const LEGEND: { state: MarkState; text: string }[] = [
  { state: 'new', text: '+ New: solid line' },
  { state: 'changed', text: '~ Changed: dashed line' },
  { state: 'removed', text: '− Removed: dotted line' },
  { state: 'same', text: 'Same: grey line' },
]

const STATE_TEXT: Record<MarkState, string> = { new: 'new', changed: 'changed', removed: 'removed', same: '' }

// The text for a screen reader: the name, the kind or the place, the state, the ops and the labels.
function cardLabel(c: FlowCard): string {
  const parts = [c.title, c.sub]
  if (STATE_TEXT[c.state]) parts.push(STATE_TEXT[c.state])
  if (c.ops.length > 0) parts.push(`ops ${c.ops.join(' ')}`)
  for (const l of c.labels) parts.push(`${markLabel(l.kind)} ${STATE_TEXT[l.state] || 'same'}`)
  return parts.join(', ')
}

// The hint of a card click, or undefined when a click does nothing.
function hintOf(c: FlowCard): string | undefined {
  if (c.resource) return 'Click to light its flows'
  if (c.node?.kind === 'section') return 'Click to show this section'
  return c.node?.file === undefined ? undefined : 'Click to open the function'
}

// The cards and the lines that touch the highlight resource. undefined lights all.
function litOf(layout: FlowLayout, key: string | undefined): ReadonlySet<string> | undefined {
  if (key === undefined || !layout.cards.some((c) => c.id === key)) return undefined
  const lit = new Set([key])
  for (const l of layout.lines) if (l.from === key || l.to === key) lit.add(l.from).add(l.to)
  return lit
}

// The text when there is no layout: no focus, marks off, or a load that is not ready.
function notReady(sv: ReturnType<typeof useServices>): JSX.Element | undefined {
  const { map, marks, store } = sv
  if (!store.focus.value) return <p class="empty">Open a file. The flow map follows the code map.</p>
  if (!marks.on.value)
    return (
      <>
        <p class="empty">The marks are off, so the flow map is empty.</p>
        <button type="button" class="btn sm" onClick={() => marks.setOn(true)}>
          Show the marks
        </button>
      </>
    )
  const flow = marks.flow.value
  if (flow.state !== 'ready') return waiting(flow, () => map.reload(), 'Loading the flows.')
  return undefined
}

// The flow map: IN resources, the sections or functions, and OUT resources, with a line for each flow.
function FlowMapEditor(_props: { target: Target }): JSX.Element {
  const sv = useServices()
  const { map, marks } = sv
  const host = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const flow = marks.flow.value
  const data = flow.state === 'ready' ? flow.value : undefined
  const kinds = marks.kinds.value
  const changeOnly = marks.changeOnly.value
  const highlight = marks.highlight.value

  useEffect(() => {
    const el = host.current
    if (!el) return
    let last = el.clientWidth
    setWidth(last)
    if (typeof ResizeObserver === 'undefined') return
    const watch = new ResizeObserver(() => {
      const w = el.clientWidth
      if (Math.abs(w - last) <= MIN_RESIZE) return
      last = w
      setWidth(w)
    })
    watch.observe(el)
    return () => watch.disconnect()
  }, [])

  const layout = useMemo(
    () => (data ? flowLayout(data, { width, kinds, changeOnly }) : undefined),
    [data, width, kinds, changeOnly],
  )
  const early = notReady(sv)
  if (early || !layout || !data)
    return (
      <div class="flow" ref={host}>
        {early}
      </div>
    )
  const lit = litOf(layout, highlight)
  const sections = data.nodes.some((n) => n.kind === 'section')
  const pick = (c: FlowCard) => {
    if (c.resource) marks.toggleHighlight(c.resource.key)
    else if (c.node?.kind === 'section') map.zoomTo(c.node.id)
    else if (c.node?.file !== undefined) map.gotoRow({ file: c.node.file, line: c.node.line ?? 1 }, c.node.id)
  }
  const heads: [keyof FlowLayout['columns'], string][] = [
    ['in', 'In'],
    ['mid', sections ? 'Sections' : 'Functions'],
    ['out', 'Out'],
  ]

  return (
    <div class="flow" ref={host}>
      <div class="flheads" style={{ width: `${layout.width}px` }}>
        {heads.map(([col, text]) => (
          <h3
            key={col}
            class="flh"
            style={{ left: `${layout.columns[col].x}px`, width: `${layout.columns[col].w}px` }}
          >
            {text}
          </h3>
        ))}
      </div>
      {layout.cards.length === 0 ? (
        <p class="empty">
          {changeOnly ? 'No flow changes in this scope.' : 'No flow for the marks that are on.'}
        </p>
      ) : (
        <div class="flcv" style={{ width: `${layout.width}px`, height: `${layout.height}px` }}>
          <svg width={layout.width} height={layout.height} aria-hidden="true">
            {layout.lines.map((l) => (
              <path
                key={`${l.from}>${l.to}`}
                class={`fl s-${l.state}${lit && !(lit.has(l.from) && lit.has(l.to)) ? ' dim' : ''}`}
                d={l.d}
              />
            ))}
          </svg>
          {layout.cards.map((c) => {
            const sign = signOf(c.state)
            const hint = hintOf(c)
            return (
              <button
                key={c.id}
                type="button"
                class={`flc s-${c.state}${lit && !lit.has(c.id) ? ' dim' : ''}`}
                style={{ left: `${c.x}px`, top: `${c.y}px`, width: `${c.w}px`, height: `${c.h}px` }}
                aria-label={cardLabel(c)}
                aria-pressed={c.resource ? highlight === c.id : undefined}
                title={hint}
                disabled={hint === undefined}
                onClick={() => pick(c)}
              >
                <span class="flt">
                  {sign && <span class={`sg s-${c.state}`}>{sign}</span>}
                  {c.title}
                </span>
                <span class="fls">
                  <span class="meta">{c.sub}</span>
                  {c.ops.length > 0 && <code class="op">{c.ops.join('')}</code>}
                  {c.labels.map((l) => (
                    <b key={l.kind} class={`mkp s-${l.state}`}>
                      {signOf(l.state)}
                      {markLabel(l.kind)}
                    </b>
                  ))}
                </span>
              </button>
            )
          })}
        </div>
      )}
      {layout.more > 0 && <p class="meta flmore">{layout.more} more</p>}
      <ul class="fllegend" aria-label="Lines">
        {LEGEND.map((l) => (
          <li key={l.state}>
            <svg width="36" height="10" aria-hidden="true">
              <path class={`fl s-${l.state}`} d="M2 5 L34 5" />
            </svg>
            {l.text}
          </li>
        ))}
        <li class="meta">Ops: C create, R read, U update, D delete, W write, S schema or serve, X run.</li>
      </ul>
    </div>
  )
}

export const flowMapKind: EditorKind = {
  id: 'flow-map',
  title: 'Flows',
  canOpen: (t) => t.kind === 'flow',
  component: FlowMapEditor,
  label: (_t, sv) => `Flows · ${sv.marks.flowFromLevel.value ? sv.map.zoomName() : sv.map.scopeName()}`,
}
