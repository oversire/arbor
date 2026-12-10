import type { ApiClient } from '../api/client'
import type { Store, Target } from '../state/store'

export type EditorContext = {
  target: Target
  store: Store
  api: ApiClient
  mode: 'code' | 'diff'
  side: 'new' | 'old'
}

// Gives CodeMirror extensions to the code view and the diff view. The next ticket narrows `unknown` to `Extension`.
export type EditorExtension = (ctx: EditorContext) => unknown
