import { effect } from '@preact/signals'
import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import type { Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { CodeView } from './codeView'

export function CodeEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { api, store, registry, explorer, active } = useServices()
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<CodeView | null>(null)
  const line = useRef(target.line)
  const [note, setNote] = useState('Loading the file.')
  line.current = target.line

  useEffect(() => {
    const parent = host.current
    if (!parent) return
    let dead = false
    const code = new CodeView(
      parent,
      api,
      { target, store, api, mode: 'code', side: 'new' },
      registry.editorExtensions(),
    )
    view.current = code
    const read = (first: boolean) =>
      code
        .refresh(first ? line.current : undefined)
        .then((n) => !dead && setNote(n))
        .catch((err: unknown) => !dead && setNote(err instanceof Error ? err.message : String(err)))
    void read(true)
    const seen = explorer.changes.peek().n
    const stop = effect(() => {
      const c = explorer.changes.value
      if (c.n !== seen && (!c.worktree || c.worktree === target.worktree)) void read(false)
    })
    const detach = active.attach({ kind: 'code' })
    return () => {
      dead = true
      stop()
      detach()
      code.destroy()
      view.current = null
    }
  }, [target.worktree, target.path, target.ref, api, store, registry, explorer, active])

  useEffect(() => {
    if (target.line !== undefined) view.current?.goTo(target.line)
  }, [target.line])

  return (
    <div class="ed">
      {note && (
        <p class="welcome" role="status">
          {note}
        </p>
      )}
      <div class="ed-host" ref={host} />
    </div>
  )
}

export const codeKind: EditorKind = {
  id: 'code',
  title: 'Code',
  canOpen: (t) => t.kind === 'code',
  component: CodeEditor,
}
