import type { JSX } from 'preact'
import { ROOT_ID } from '../../codemap/sections'
import type { Marks } from '../../codemap/types'
import type { Loadable } from '../../state/store'
import { useServices } from '../../workbench/registry'
import { FileMarks } from './FileMarks'
import { ImpactBody } from './ImpactBody'
import type { EffectiveScope } from './model'
import { OutlineBody } from './OutlineBody'
import { RootMarks } from './RootMarks'
import { TouchesBody } from './TouchesBody'

// The message for a load that is not ready: an error with a retry button, or a loading line.
export function waiting(l: Loadable<unknown>, retry: () => void, loading: string): JSX.Element {
  if (l.state === 'error') {
    return (
      <div class="mpad">
        <p class="err" role="alert">
          {l.error.message}
        </p>
        <button type="button" class="btn sm" onClick={retry}>
          Try again
        </button>
      </div>
    )
  }
  return (
    <p class="empty mpad" role="status">
      {loading}
    </p>
  )
}

// The marks part above the body, for the scope that is shown.
function marksPart(scope: EffectiveScope, section: string | undefined, m: Marks): JSX.Element | null {
  if (scope === 'change') return <TouchesBody marks={m} />
  if (scope === 'file') return <FileMarks marks={m} />
  if (scope !== 'section') return null
  return section === ROOT_ID ? <RootMarks marks={m} /> : <TouchesBody marks={m} />
}

// The part below the treemap, for the scope that is shown.
export function MapBody(): JSX.Element {
  const { map, marks, explorer, store } = useServices()
  const scope = map.effectiveScope.value
  const detail = marks.detail.value
  const top =
    marks.on.value && detail.state === 'ready' ? marksPart(scope, map.focusSection.value, detail.value) : null
  const retry = () => map.reload()
  let body: JSX.Element
  if (scope === 'change') {
    const impact = map.impact.value
    const main = explorer.worktree(store.focus.value?.worktree ?? '')?.main ?? false
    body =
      impact.state === 'ready' ? (
        <ImpactBody impact={impact.value} main={main} />
      ) : (
        waiting(impact, retry, 'Loading.')
      )
  } else if (scope === 'section' && map.focusSection.value === undefined) {
    body = <p class="empty mpad">This file is in no section.</p>
  } else {
    const outline = map.outline.value
    body =
      outline.state === 'ready' ? (
        <OutlineBody outline={outline.value} />
      ) : (
        waiting(outline, retry, 'Loading.')
      )
  }
  return (
    <div class="mbody">
      {top}
      {body}
    </div>
  )
}
