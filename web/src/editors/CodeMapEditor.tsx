import type { JSX } from 'preact'
import type { Target } from '../state/store'
import { CodeMap } from '../views/codemap/CodeMap'
import { FollowButton } from '../views/codemap/FollowButton'
import { HistoryButtons } from '../views/codemap/HistoryButtons'
import type { EditorKind } from '../workbench/registry'

// The code map in an editor tab, with a larger treemap.
function CodeMapEditor(_props: { target: Target }): JSX.Element {
  return (
    <div class="cmtab">
      <div class="cmtools">
        <HistoryButtons />
        <FollowButton />
      </div>
      <CodeMap wide />
    </div>
  )
}

export const codeMapKind: EditorKind = {
  id: 'code-map',
  title: 'Code map',
  canOpen: (t) => t.kind === 'map',
  component: CodeMapEditor,
  label: (_t, sv) => `Code map · ${sv.map.scopeName()}`,
}
