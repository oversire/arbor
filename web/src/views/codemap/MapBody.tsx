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

// The marks of the scope that is shown. The symbol scope shows the marks of its file.
function marksPart(scope: EffectiveScope, section: string | undefined, m: Marks): JSX.Element | null {
  if (scope === 'change') return <TouchesBody marks={m} />
  if (scope === 'file' || scope === 'symbol') return <FileMarks marks={m} />
  if (scope !== 'section' && scope !== 'entries') return null
  return section === ROOT_ID ? <RootMarks marks={m} /> : <TouchesBody marks={m} />
}

// The text of the Map tab when it has no marks part: off, loading, or no marks for the scope.
function marksWait(on: boolean, detail: Loadable<Marks>, retry: () => void): JSX.Element {
  if (!on) return <p class="empty mpad">The marks are off. Turn them on above.</p>
  if (detail.state !== 'ready' && detail.state !== 'idle') return waiting(detail, retry, 'Loading.')
  return <p class="empty mpad">No marks for this scope.</p>
}

// The part below the treemap. The Map tab shows the marks of the scope. The Calls tab shows the calls of the scope.
export function MapBody(props: { view: 'calls' | 'map' }): JSX.Element {
  const { map, marks, explorer, store } = useServices()
  const scope = map.effectiveScope.value
  const detail = marks.detail.value
  const top =
    marks.on.value && detail.state === 'ready' ? marksPart(scope, map.focusSection.value, detail.value) : null
  const retry = () => map.reload()
  if (props.view === 'map') return <div class="mbody">{top ?? marksWait(marks.on.value, detail, retry)}</div>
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
        <OutlineBody outline={outline.value} wide={false} />
      ) : (
        waiting(outline, retry, 'Loading.')
      )
  }
  return <div class="mbody">{body}</div>
}
