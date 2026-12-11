import type { JSX } from 'preact'
import { markLabel, signOf } from '../../codemap/marks'
import { shortId } from '../../codemap/symbols'
import type { Mark } from '../../codemap/types'
import { useServices } from '../../workbench/registry'

// One chip for each visible mark: sign, kind and value, for example "+SQL DELETE events".
export function MarkChips(props: { marks: readonly Mark[] }): JSX.Element | null {
  const { marks: model } = useServices()
  const kinds = model.kinds.value
  const changeOnly = model.changeOnly.value
  const shown = props.marks.filter((m) => kinds.has(m.kind) && !(changeOnly && m.state === 'same'))
  if (!model.on.value || shown.length === 0) return null
  return (
    <span class="fx">
      {shown.map((m) => (
        <span
          key={`${m.kind}|${m.fact}|${m.value}|${m.line}`}
          class={`fxc k-${m.kind} s-${m.state}`}
          title={`${m.state}${m.detail ? `: ${m.detail}` : ''}`}
        >
          <b>
            {signOf(m.state)}
            {markLabel(m.kind)}
          </b>
          {m.op && <span class="op">{m.op}</span>}
          {m.kind === 'loop' ? shortId(m.value) : m.value}
        </span>
      ))}
    </span>
  )
}
