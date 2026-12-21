import { effect } from '@preact/signals'
import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { type Tab, type Target, tabId } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { BlobBanner } from './BlobBanner'
import { ConflictView } from './ConflictView'
import { CodeView } from './codeView'

export function CodeEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { api, store, registry, explorer, active, edit } = useServices()
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<CodeView | null>(null)
  const line = useRef(target.line)
  const mine = useRef('')
  const [note, setNote] = useState('Loading the file.')
  const id = tabId(target)
  const session = edit.edits.value.get(id)
  line.current = target.line

  useEffect(() => {
    const parent = host.current
    if (!parent) return
    let dead = false
    const tab = (): Tab =>
      store.tabs.peek().find((t) => t.id === id) ?? { id, target, title: '', preview: false }
    const cancel = () => {
      const s = edit.session(id)
      if (s && edit.cancel(id)) {
        code.discard(s.original)
        void read(false)
      }
    }
    const code = new CodeView(
      parent,
      api,
      { target, store, api, mode: 'code', side: 'new' },
      registry.editorExtensions(),
      {
        onChange: (text) => edit.changed(id, text),
        onDisk: (revision) => edit.disk(id, revision),
        onEscape: cancel,
      },
    )
    view.current = code
    const read = (first: boolean) =>
      code
        .refresh(first ? line.current : undefined)
        .then((n) => !dead && setNote(n))
        .catch((err: unknown) => !dead && setNote(err instanceof Error ? err.message : String(err)))
    void read(true).then(() => {
      const s = edit.session(id)
      if (dead || !s) return
      code.resume(s.buffer ?? s.original)
      edit.disk(id, code.snapshot()?.revision ?? s.revision)
    })
    const seen = explorer.changes.peek().n
    const stop = effect(() => {
      const c = explorer.changes.value
      if (c.n !== seen && (!c.worktree || c.worktree === target.worktree)) void read(false)
    })
    const detach = active.attach({
      kind: 'code',
      edit: async () => {
        await edit.loadSettings()
        const can = edit.canEdit(tab())
        const file = code.snapshot()
        if (!can.ok) store.message.value = can.reason
        else if (!file) store.message.value = 'This file has no text to edit.'
        else if (edit.startEdit(tab(), file)) code.setEditable(true)
      },
      save: async () => {
        mine.current = code.text()
        if (await edit.save(tab(), mine.current)) code.markSaved(edit.session(id)?.revision ?? '')
      },
      cancel,
    })
    return () => {
      dead = true
      stop()
      detach()
      if (edit.session(id)) edit.stash(id, code.text())
      code.destroy()
      view.current = null
    }
  }, [target.worktree, target.path, target.ref, id, api, store, registry, explorer, active, edit])

  useEffect(() => {
    if (target.line !== undefined) view.current?.goTo(target.line)
  }, [target.line])

  const conflict = session?.status === 'conflict'
  const tab = store.tabs.value.find((t) => t.id === id) ?? { id, target, title: '', preview: false }
  return (
    <div class={session ? 'ed editing' : 'ed'}>
      {note && (
        <p class="welcome" role="status">
          {note}
        </p>
      )}
      {conflict && session && (
        <ConflictView
          session={session}
          mine={mine.current}
          context={{ target, store, api, mode: 'diff', side: 'old' }}
          onKeep={() => {
            void edit.keepMine(tab, mine.current).then((ok) => {
              if (ok) view.current?.markSaved(edit.session(id)?.revision ?? '')
            })
          }}
          onTheirs={() => {
            const theirs = edit.takeTheirs(id)
            if (theirs) view.current?.setText(theirs.text, theirs.revision)
          }}
          onCancel={() => edit.backToEditing(id)}
        />
      )}
      <BlobBanner target={target} />
      <div class={conflict ? 'ed-host hide' : 'ed-host'} ref={host} />
    </div>
  )
}

export const codeKind: EditorKind = {
  id: 'code',
  title: 'Code',
  canOpen: (t) => t.kind === 'code',
  component: CodeEditor,
}
