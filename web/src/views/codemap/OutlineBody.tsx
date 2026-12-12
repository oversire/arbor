import type { JSX } from 'preact'
import type { Outline } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { CallsTable } from './CallsTable'
import { MapRow } from './MapRow'
import { SymbolCard } from './SymbolCard'

// The body of the symbol, file, section and entries scopes: the callers and the Calls table. The panel (narrow)
// also shows the card of the symbol. The Calls tab (wide) has the inspector in its place.
export function OutlineBody(props: { outline: Outline; wide: boolean }): JSX.Element {
  const { map } = useServices()
  const { outline, wide } = props
  const home = outline.symbol?.section ?? outline.rows[0]?.section
  const callers = outline.called_by ?? []
  const tools = !wide && (
    <div class="cnarrow">
      <label class="cchk">
        <input
          type="checkbox"
          checked={map.changesOnly.value}
          onChange={(e) => map.setChangesOnly(e.currentTarget.checked)}
        />
        Changes only
      </label>
      {outline.stale && (
        <span class="cstale" role="status">
          Updating the index.
        </span>
      )}
    </div>
  )
  const roots = outline.rows.filter((r) => r.depth === 0).length
  if (outline.focus.kind !== 'symbol') {
    return (
      <>
        <h4 class="mh">
          {outline.title} · {roots}
        </h4>
        {tools}
        <CallsTable wide={wide} />
      </>
    )
  }
  return (
    <>
      {!wide && outline.symbol && <SymbolCard symbol={outline.symbol} change={outline.symbol_change} />}
      <h4 class="mh">Called by · {callers.length}</h4>
      {callers.length > 0 ? (
        <div role="tree" aria-label="Called by">
          {callers.map((r) => (
            <MapRow
              key={r.id}
              row={r}
              path={`up:${r.id}`}
              lead="↑"
              level={0}
              {...(home === undefined ? {} : { home })}
            />
          ))}
        </div>
      ) : (
        <p class="empty">Nothing in the index calls it.</p>
      )}
      <h4 class="mh">Calls · {roots}</h4>
      {tools}
      {roots > 0 || outline.root ? (
        <CallsTable wide={wide} />
      ) : (
        <p class="empty">No calls to indexed functions.</p>
      )}
    </>
  )
}
