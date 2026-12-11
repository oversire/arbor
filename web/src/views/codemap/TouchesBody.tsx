import type { JSX } from 'preact'
import { MARK_KINDS, markLabel, signOf } from '../../codemap/marks'
import type { MarkState, Marks, Resource } from '../../codemap/types'
import { useServices } from '../../workbench/registry'

const ORDER: Record<MarkState, number> = { new: 0, changed: 1, removed: 2, same: 3 }
const KIND_ORDER = new Map(MARK_KINDS.map((k, i) => [k.kind, i]))

function byState(a: Resource, b: Resource): number {
  return (
    ORDER[a.state] - ORDER[b.state] ||
    (KIND_ORDER.get(a.kind) ?? 0) - (KIND_ORDER.get(b.kind) ?? 0) ||
    a.name.localeCompare(b.name)
  )
}

// The resources of a section: what its code reads, writes, calls and waits for. A click lights the files.
export function TouchesBody(props: { marks: Marks }): JSX.Element | null {
  const { marks } = useServices()
  const kinds = marks.kinds.value
  const changeOnly = marks.changeOnly.value
  const key = marks.highlight.value
  const rows = props.marks.resources
    .filter((r) => kinds.has(r.kind) && !(changeOnly && r.state === 'same'))
    .sort(byState)
  if (changeOnly && rows.length === 0) return null
  const names = new Map<string, number>()
  for (const r of rows) names.set(r.name, (names.get(r.name) ?? 0) + 1)
  return (
    <div class="touches">
      <h4 class="mh">What it touches · {rows.length}</h4>
      {rows.length === 0 && <p class="empty">No mark that is on.</p>}
      {rows.map((r) => {
        const sign = signOf(r.state)
        const pressed = key === r.key
        return (
          <div key={r.key}>
            <button
              type="button"
              class={`touch s-${r.state}`}
              aria-pressed={pressed}
              title={pressed ? 'Click to stop the highlight' : 'Click to light the files in the treemap'}
              onClick={() => marks.toggleHighlight(r.key)}
            >
              <b class="tk">{markLabel(r.kind)}</b>
              <span class="tn">
                {r.name}
                {r.dir && (names.get(r.name) ?? 0) > 1 && <span class="meta"> · {r.dir}</span>}
              </span>
              {r.ops.length > 0 && <code class="op">{r.ops.join('')}</code>}
              <span class="meta">
                {r.files.length} {r.files.length === 1 ? 'file' : 'files'}
              </span>
              {sign && (
                <span class={`sg s-${r.state}`} title={r.state}>
                  {sign}
                </span>
              )}
            </button>
            {pressed && (
              <ul class="tfiles">
                {r.files.map((f) => (
                  <li key={f}>{f}</li>
                ))}
              </ul>
            )}
          </div>
        )
      })}
    </div>
  )
}
