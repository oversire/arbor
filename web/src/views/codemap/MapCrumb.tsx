import type { JSX } from 'preact'
import { shortId } from '../../codemap/symbols'
import { useServices } from '../../workbench/registry'

// The place of the focus: worktree, section, file and symbol, as far as the scope shows them.
export function MapCrumb(props: { folders: boolean }): JSX.Element {
  const { map, store, explorer } = useServices()
  const focus = store.focus.value
  const wt = focus ? explorer.worktree(focus.worktree) : undefined
  const scope = map.effectiveScope.value
  const show = map.show.value
  const section =
    show.state === 'ready'
      ? show.value.sections.find((s) => s.id === map.focusSection.value)?.name
      : undefined
  const symbol = map.focusSymbol.value
  const trail = [
    wt?.name ?? focus?.worktree,
    scope === 'change' || props.folders ? undefined : section,
    scope === 'file' || scope === 'symbol' ? focus?.path?.split('/').pop() : undefined,
    scope === 'symbol' && symbol ? shortId(symbol) : undefined,
  ].filter((p): p is string => p !== undefined && p !== '')
  return (
    <div class="mcrumb">
      {trail.join(' › ')}
      {props.folders && ' · Folders lens'}
      {wt && !wt.main && wt.branch && <span class="meta"> · {wt.branch}</span>}
    </div>
  )
}
