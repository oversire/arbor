import type { JSX } from 'preact'
import type { Target } from '../state/store'
import { CallsToolbar } from '../views/codemap/CallsToolbar'
import { sideButton } from '../views/codemap/history'
import { ImpactBody } from '../views/codemap/ImpactBody'
import { Inspector } from '../views/codemap/Inspector'
import { waiting } from '../views/codemap/MapBody'
import { OutlineBody } from '../views/codemap/OutlineBody'
import { type EditorKind, useServices } from '../workbench/registry'

// The Calls tab: the tool row, the Calls table with its cost columns, and the inspector of the selected call.
function CodeMapEditor(_props: { target: Target }): JSX.Element {
  const { map, store, explorer } = useServices()
  const focus = store.focus.value
  const change = map.effectiveScope.value === 'change'
  const retry = () => map.reload()
  let body: JSX.Element
  if (!focus) body = <p class="empty mpad">Open a file. The calls follow the editor.</p>
  else if (!focus.worktree) body = <p class="empty mpad">This file is not in a repo, so it has no calls.</p>
  else if (change) {
    const impact = map.impact.value
    body =
      impact.state === 'ready' ? (
        <ImpactBody impact={impact.value} main={explorer.worktree(focus.worktree)?.main ?? false} />
      ) : (
        waiting(impact, retry, 'Loading.')
      )
  } else {
    const outline = map.outline.value
    body =
      outline.state === 'ready' ? (
        <OutlineBody outline={outline.value} wide />
      ) : map.indexState.value === 'folders' ? (
        <p class="empty mpad">This repo has no index of functions, so it has no calls.</p>
      ) : (
        waiting(outline, retry, 'Loading.')
      )
  }
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: the mouse side buttons are a short way; the tool buttons and Alt+arrows do the same
    <div
      class="cmtab"
      onMouseDown={(e) => sideButton(map, e, false)}
      onMouseUp={(e) => sideButton(map, e, true)}
    >
      <CallsToolbar />
      <div class="calls">
        <div class="cwrap">{body}</div>
        {!change && <Inspector />}
      </div>
    </div>
  )
}

export const codeMapKind: EditorKind = {
  id: 'code-map',
  title: 'Calls',
  canOpen: (t) => t.kind === 'map',
  component: CodeMapEditor,
  label: (_t, sv) => `Calls · ${sv.map.callsName()}`,
}
