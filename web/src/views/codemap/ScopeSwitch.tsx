import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { type MapScope, SCOPES } from './model'

const LABELS: Record<MapScope, string> = {
  auto: 'Auto',
  symbol: 'Symbol',
  file: 'File',
  section: 'Section',
  entries: 'Entry points',
  change: 'Change',
}

export function ScopeSwitch(): JSX.Element {
  const { map } = useServices()
  const chosen = map.mapScope.value
  const effective = map.effectiveScope.value
  return (
    <fieldset class="mseg seg">
      <legend class="vh">Map scope</legend>
      {SCOPES.map((s) => {
        const now = chosen === 'auto' && s === effective
        return (
          <button
            key={s}
            type="button"
            class={now ? 'msb eff' : 'msb'}
            aria-pressed={chosen === s}
            title={now ? 'Auto shows this scope now' : ''}
            onClick={() => map.setMapScope(s)}
          >
            {LABELS[s]}
            {now && <span class="vh"> (shown now)</span>}
          </button>
        )
      })}
    </fieldset>
  )
}
