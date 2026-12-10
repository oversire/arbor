import { MergeView } from '@codemirror/merge'
import type { Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import type { JSX } from 'preact'
import { useEffect, useRef } from 'preact/hooks'
import type { EditSession } from '../state/edit'
import { baseExtensions, EditAccess, type EditorContext } from './extensions'
import { langOf, loadLanguage } from './languages'

type Props = {
  session: EditSession
  mine: string
  context: EditorContext
  onKeep(): void
  onTheirs(): void
  onCancel(): void
}

// Shows the text of the user and the file on disk side by side, after a save found a newer file.
export function ConflictView(props: Props): JSX.Element {
  const { session, mine, context, onKeep, onTheirs, onCancel } = props
  const host = useRef<HTMLDivElement>(null)
  const theirs = session.theirs?.text ?? ''

  useEffect(() => {
    const parent = host.current
    if (!parent) return
    let merge: MergeView | undefined
    let dead = false
    void loadLanguage(langOf(context.target.path)).then((lang) => {
      if (dead) return
      const side = (): Extension[] => [
        baseExtensions({ ...context, mode: 'diff', side: 'old' }, lang, [], new EditAccess()),
        EditorView.editable.of(false),
      ]
      merge = new MergeView({
        a: { doc: mine, extensions: side() },
        b: { doc: theirs, extensions: side() },
        parent,
        highlightChanges: true,
        gutter: true,
      })
    })
    return () => {
      dead = true
      merge?.destroy()
    }
  }, [mine, theirs, context])

  return (
    <section class="cv" aria-label="The file changed on disk">
      <p class="cv-msg" role="alert">
        <span aria-hidden="true">▲ </span>
        {session.message || 'The file changed since you read it.'} Choose which text to keep.
      </p>
      <div class="cv-heads">
        <span>Your text</span>
        <span>On disk</span>
      </div>
      <div class="cv-host" ref={host} />
      <div class="cv-act">
        <button type="button" class="btn sm pri" onClick={onKeep} disabled={session.status === 'saving'}>
          Keep mine
        </button>
        <button type="button" class="btn sm" onClick={onTheirs}>
          Use the file on disk
        </button>
        <button type="button" class="btn sm" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </section>
  )
}
