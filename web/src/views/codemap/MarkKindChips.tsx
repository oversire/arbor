import type { JSX } from 'preact'
import { markLabel, signOf } from '../../codemap/marks'
import type { MarkCount } from '../../codemap/types'
import { useServices } from '../../workbench/registry'

// One chip for each visible kind, with its count. A pressed chip dims the cells without that kind.
export function MarkKindChips(props: { counts: readonly MarkCount[] }): JSX.Element | null {
  const { marks } = useServices()
  const only = marks.only.value
  if (props.counts.length === 0) return null
  return (
    <fieldset class="mkcs">
      <legend class="vh">Dim the cells without a mark kind</legend>
      {props.counts.map((c) => (
        <button
          key={c.kind}
          type="button"
          class={`mkc s-${c.state}`}
          aria-pressed={only === c.kind}
          onClick={() => marks.toggleOnly(c.kind)}
        >
          {signOf(c.state)}
          {markLabel(c.kind)} {c.count > 0 ? c.count : c.removed}
        </button>
      ))}
    </fieldset>
  )
}
