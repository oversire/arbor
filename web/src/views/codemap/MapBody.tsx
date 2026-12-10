import type { JSX } from 'preact'
import type { Loadable } from '../../state/store'
import { useServices } from '../../workbench/registry'
import { ImpactBody } from './ImpactBody'
import { OutlineBody } from './OutlineBody'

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

// The part below the treemap, for the scope that is shown.
export function MapBody(): JSX.Element {
  const { map, explorer, store } = useServices()
  const scope = map.effectiveScope.value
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
  return <div class="mbody">{body}</div>
}
