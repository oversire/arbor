import type { JSX } from 'preact'
import { markLabel, signOf } from '../../codemap/marks'
import type { Marks } from '../../codemap/types'
import { useServices } from '../../workbench/registry'

// The marks of the root: a summary line and the cells with the most visible marks first.
export function RootMarks(props: { marks: Marks }): JSX.Element {
  const { map, marks } = useServices()
  const rows = props.marks.cells
    .map((c) => {
      const shown = marks.visible(c.marks)
      return { c, shown, n: shown.reduce((n, m) => n + m.count + m.removed, 0) }
    })
    .sort((a, b) => b.n - a.n || a.c.name.localeCompare(b.c.name))
  const sections = rows.filter((r) => r.c.kind === 'section')
  const marked = sections.filter((r) => r.n > 0).length
  return (
    <div class="rmarks">
      <p class="msum">
        {marked} of {sections.length} sections have a mark that is on.
      </p>
      {rows.map(({ c, shown, n }) => (
        <button
          key={c.id}
          type="button"
          class="touch"
          onClick={() => (c.kind === 'section' ? map.zoomTo(c.id) : map.openRootFile(c.id))}
        >
          <span class="tn">{c.name}</span>
          <span class="mkps">
            {shown.map((m) => (
              <span key={m.kind} class={`mkp s-${m.state}`}>
                {signOf(m.state)}
                {markLabel(m.kind)} {m.count > 0 ? m.count : m.removed}
              </span>
            ))}
            {n === 0 && <span class="meta">No marks</span>}
          </span>
        </button>
      ))}
    </div>
  )
}
