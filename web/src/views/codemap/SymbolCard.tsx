import type { JSX } from 'preact'
import { displayName } from '../../codemap/symbols'
import type { CodeSymbol, SymbolChange } from '../../codemap/types'
import { FactChips } from './FactChips'

export function SymbolCard(props: { symbol: CodeSymbol; change?: SymbolChange | undefined }): JSX.Element {
  const { symbol: s, change } = props
  const tests = s.test_count ?? 0
  return (
    <div class={`fcard${change ? ' chgc' : ''}`}>
      <div>
        <code class="fn">{displayName(s)}</code>
        {change && (
          <span class="osc cg">
            {change.kind} +{change.added} −{change.removed} in this worktree
          </span>
        )}
      </div>
      {s.purpose && <div class="pu">{s.purpose}</div>}
      <FactChips facts={s.facts} />
      <div class="meta">
        {s.file}:{s.lines[0]}
        {!s.test && ` · ${tests} ${tests === 1 ? 'test reaches' : 'tests reach'} it`}
      </div>
    </div>
  )
}
