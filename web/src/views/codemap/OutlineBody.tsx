import type { JSX } from 'preact'
import type { Outline } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { MapRow } from './MapRow'
import { treeRows } from './outlineTree'
import { SymbolCard } from './SymbolCard'

// The body of the symbol, file and section scopes: the card, the callers and the call tree.
export function OutlineBody(props: { outline: Outline }): JSX.Element {
  const { map } = useServices()
  const { outline } = props
  const tree = treeRows(outline.rows, map.expanded.value, map.children.value)
  const home = outline.symbol?.section ?? outline.rows[0]?.section
  const callers = outline.called_by ?? []
  const calls = (
    <div role="tree" aria-label="Calls">
      {tree.map((t) => (
        <MapRow
          key={t.key}
          row={t.row}
          path={t.key}
          level={t.level}
          open={t.open}
          loaded={t.loaded}
          {...(home === undefined ? {} : { home })}
        />
      ))}
    </div>
  )
  if (outline.focus.kind !== 'symbol') {
    return (
      <>
        <h4 class="mh">
          {outline.title} · {outline.rows.filter((r) => r.depth === 0).length}
        </h4>
        {tree.length > 0 ? calls : <p class="empty">No indexed function here.</p>}
      </>
    )
  }
  return (
    <>
      {outline.symbol && <SymbolCard symbol={outline.symbol} change={outline.symbol_change} />}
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
      <h4 class="mh">Calls · {outline.rows.filter((r) => r.depth === 0).length}</h4>
      {tree.length > 0 ? calls : <p class="empty">No calls to indexed functions.</p>}
    </>
  )
}
