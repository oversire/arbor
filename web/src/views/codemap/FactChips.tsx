import type { JSX } from 'preact'
import { shortId } from '../../codemap/symbols'
import type { Fact } from '../../codemap/types'

// One chip for each fact. The kind comes first as text, so the color is not the only signal: "db DELETE events".
export function FactChips(props: { facts: readonly Fact[] | undefined }): JSX.Element | null {
  const facts = props.facts ?? []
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
