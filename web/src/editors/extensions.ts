import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { codeFolding, foldGutter, foldKeymap } from '@codemirror/language'
import { highlightSelectionMatches, search, searchKeymap } from '@codemirror/search'
import { Compartment, EditorState, type Extension } from '@codemirror/state'
import {
  EditorView,
  highlightActiveLine,
  highlightActiveLineGutter,
  keymap,
  lineNumbers,
} from '@codemirror/view'
import type { ApiClient } from '../api/client'
import type { Store, Target } from '../state/store'
import { arborTheme, schemeExtension } from './theme'

export type EditorContext = {
  target: Target
  store: Store
  api: ApiClient
  mode: 'code' | 'diff'
  side: 'new' | 'old'
}

// Gives CodeMirror extensions to the code view and the diff view.
export type EditorExtension = (ctx: EditorContext) => Extension

// Keeps the read-only state in a Compartment. The edit mode turns it off with `set`.
// A read-only view stays focusable, so the keys and the search work.
export class EditAccess {
  private readonly slot = new Compartment()

  extension(readOnly: boolean): Extension {
    return this.slot.of(EditorState.readOnly.of(readOnly))
  }

  set(view: EditorView, readOnly: boolean): void {
    view.dispatch({ effects: this.slot.reconfigure(EditorState.readOnly.of(readOnly)) })
  }
}

// Reports the cursor to the store one time for each frame. side 'old' reports a cursor on the old side of a diff.
export function cursorReporter(ctx: EditorContext, side?: 'old'): Extension {
  let frame = 0
  return EditorView.updateListener.of((u) => {
    if (!u.selectionSet || frame) return
    frame = requestAnimationFrame(() => {
      frame = 0
      const head = u.view.state.selection.main.head
      const line = u.view.state.doc.lineAt(head)
      const col = head - line.from + 1
      ctx.store.setCursor(
        side === 'old' ? { line: line.number, col, side: 'old' } : { line: line.number, col },
      )
    })
  })
}

export function baseExtensions(
  ctx: EditorContext,
  lang: Extension | null,
  ext: EditorExtension[],
  access: EditAccess,
): Extension[] {
  return [
    schemeExtension(),
    arborTheme,
    lineNumbers(),
    foldGutter(),
    codeFolding(),
    highlightActiveLine(),
    highlightActiveLineGutter(),
    highlightSelectionMatches(),
    search({ top: true }),
    history(),
    keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap, ...foldKeymap]),
    access.extension(true),
    lang ?? [],
    ...(ctx.side === 'new' ? [cursorReporter(ctx)] : []),
    ...ext.map((e) => e(ctx)),
  ]
}
