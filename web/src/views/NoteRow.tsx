import type { JSX } from 'preact'
import { useState } from 'preact/hooks'
import type { NoteKind } from '../api/types'
import { useServices } from '../workbench/registry'
import { KindChip } from './KindChip'
import { KINDS, type NoteView, noteLocation, SHAPE } from './notes'

// One note in the list of the panel. Edit opens a form in place, so it works for an outdated note too.
export function NoteRow(props: { note: NoteView; prefix: string }): JSX.Element {
  const { notes } = useServices()
  const { note, prefix } = props
  const [editing, setEditing] = useState(false)
  const [kind, setKind] = useState(note.kind)
  const [text, setText] = useState(note.text)

  const save = async () => {
    const value = text.trim()
    if (value === '') return
    await notes.edit(note.worktree, note.id, { kind, text: value })
    setEditing(false)
  }

  if (editing) {
    return (
      <li class="note-edit">
        <form
          aria-label="Edit the note"
          onSubmit={(e) => {
            e.preventDefault()
            void save()
          }}
          onKeyDown={(e) => {
            if (e.key === 'Escape') setEditing(false)
            else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) void save()
          }}
        >
          <select
            aria-label="Kind of the note"
            value={kind}
            onChange={(e) => setKind(e.currentTarget.value as NoteKind)}
          >
            {KINDS.map((k) => (
              <option key={k} value={k}>
                {SHAPE[k]} {k}
              </option>
            ))}
          </select>
          <textarea
            aria-label="Text of the note"
            rows={3}
            value={text}
            ref={(el) => el?.focus()}
            onInput={(e) => setText(e.currentTarget.value)}
          />
          <button type="submit" class="btn sm pri">
            Save the note
          </button>
          <button type="button" class="btn sm" onClick={() => setEditing(false)}>
            Cancel
          </button>
        </form>
      </li>
    )
  }
  return (
    <li>
      <button
        type="button"
        class="nloc"
        disabled={!note.path}
        onClick={() => notes.open(note)}
        title="Open the file at this line"
      >
        {noteLocation(note, prefix)}
      </button>
      <KindChip kind={note.kind} />
      {note.outdated && (
        <span class="chip k-outdated">
          <span class="shape" aria-hidden="true">
            ⊘
          </span>{' '}
          outdated
        </span>
      )}
      <span class="nt">{note.text}</span>
      <button type="button" class="btn sm" onClick={() => setEditing(true)}>
        Edit
      </button>
      <button
        type="button"
        class="xi"
        aria-label="Remove the note"
        onClick={() => void notes.remove(note.worktree, note.id)}
      >
        ×
      </button>
    </li>
  )
}
