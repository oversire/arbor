import type { JSX } from 'preact'
import { markKindOf } from '../../codemap/marks'
import { shortId } from '../../codemap/symbols'
import type { Fact } from '../../codemap/types'
import { useServices } from '../../workbench/registry'

// One chip for each fact. The kind comes first as text, so the color is not the only signal: "db DELETE events".
// A fact with a mark kind shows only when the marks and its kind are on.
export function FactChips(props: { facts: readonly Fact[] | undefined }): JSX.Element | null {
  const { marks } = useServices()
  const on = marks.on.value
  const kinds = marks.kinds.value
  const facts = (props.facts ?? []).filter((f) => {
    const k = markKindOf(f)
    return k === undefined || (on && kinds.has(k))
  })
  if (facts.length === 0) return null
  return (
    <span class="fx">
      {facts.map((f) => (
        <span key={`${f.kind}|${f.value}|${f.line}`} class={`fxc k-${f.kind}`} title={f.detail ?? ''}>
          <b>{f.kind}</b>
          {f.kind === 'loop' ? shortId(f.value) : f.value}
        </span>
      ))}
    </span>
  )
}
