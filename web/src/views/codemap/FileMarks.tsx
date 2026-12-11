import type { JSX } from 'preact'
import type { Mark, Marks } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { MarkChips } from './MarkChips'

// A new or changed SQL text, with its sign: "+ new text" and, for a change, "− old text".
function sqlOf(m: Mark): JSX.Element | null {
  if (m.kind !== 'sql' || !m.detail || (m.state !== 'new' && m.state !== 'changed')) return null
  return (
    <pre key={`${m.line}|${m.value}`} class={`sqlx s-${m.state}`}>
      {`+ ${m.detail}`}
      {m.state === 'changed' && m.base ? `\n− ${m.base}` : ''}
    </pre>
  )
}

// The functions of the file that have visible marks.
export function FileMarks(props: { marks: Marks }): JSX.Element {
  const { map, marks } = useServices()
  const kinds = marks.kinds.value
  const changeOnly = marks.changeOnly.value
  const file = map.focusPath.value ?? props.marks.focus.id
  const rows = props.marks.symbols
    .map((s) => ({
      s,
      shown: s.marks.filter((m) => kinds.has(m.kind) && !(changeOnly && m.state === 'same')),
    }))
    .filter((r) => r.shown.length > 0)
  const n = rows.reduce((sum, r) => sum + r.shown.length, 0)
  return (
    <div class="fmarks">
      <h4 class="mh">Marks in this file · {n}</h4>
      {rows.length === 0 && <p class="empty">No mark that is on.</p>}
      {rows.map(({ s, shown }) => (
        <div key={s.id} class={`fmr${s.change ? ' c' : ''}`}>
          <button type="button" class="mgo" onClick={() => map.gotoRow({ file, line: s.line }, s.id)}>
            <code class="fn">{s.name}</code>
            {s.change && <span class={`osc${s.change === 'removed' ? '' : ' cg'}`}>{s.change}</span>}
            <MarkChips marks={shown} />
          </button>
          {shown.map(sqlOf)}
        </div>
      ))}
    </div>
  )
}
