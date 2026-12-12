import type { JSX } from 'preact'
import { shortId } from '../../codemap/symbols'
import { useServices } from '../../workbench/registry'
import { FollowButton } from './FollowButton'
import { HistoryButtons } from './HistoryButtons'
import { MarksMenu } from './MarksMenu'

// The tool row of the Calls tab: the history, the place, and the switches of the table.
export function CallsToolbar(): JSX.Element {
  const { map, store, explorer } = useServices()
  const { at, size } = map.history.place.value
  const scope = map.effectiveScope.value
  const tree = map.tree.value
  const outline = map.outline.value
  const stale = outline.state === 'ready' && outline.value.stale === true
  const wt = explorer.worktree(store.focus.value?.worktree ?? '')
  const compare = !wt || wt.main ? 'none' : (wt.status?.base.ref ?? 'none')
  const show = map.show.value
  const dialect = show.state === 'ready' ? show.value.indexers.find((i) => i.dialect)?.dialect : undefined
  return (
    <div class="ctools">
      <HistoryButtons />
      {size > 0 && (
        <span class="cstep">
          {at} of {size}
        </span>
      )}
      <nav aria-label="Place" class="cplace">
        <button type="button" class="lnk" disabled={!store.focus.value} onClick={() => map.showAllEntries()}>
          All entry points
        </button>
        {scope !== 'entries' && (
          <>
            <span aria-hidden="true">›</span>
            <span>{map.scopeName()}</span>
          </>
        )}
        {tree !== undefined && (
          <>
            <span aria-hidden="true">›</span>
            <strong class="cmono">{shortId(tree)}</strong>
          </>
        )}
      </nav>
      {stale && (
        <span class="cstale" role="status">
          Updating the index.
        </span>
      )}
      <div class="cright">
        <label class="cchk">
          <input
            type="checkbox"
            checked={map.changesOnly.value}
            onChange={(e) => map.setChangesOnly(e.currentTarget.checked)}
          />
          Changes only
        </label>
        <span class="cbox">
          Compare: <strong>{compare}</strong>
        </span>
        {dialect && (
          <span class="cbox">
            Dialect: <strong>{dialect}</strong>
          </span>
        )}
        <MarksMenu />
        <button type="button" class="btn sm" onClick={() => map.openAll()}>
          Open all
        </button>
        <button type="button" class="btn sm" onClick={() => map.closeAll()}>
          Close all
        </button>
        <FollowButton />
      </div>
    </div>
  )
}
