import type { JSX } from 'preact'
import { useServices } from '../workbench/registry'
import { NoteRow } from './NoteRow'

// The repo name of a worktree id, for the group scope.
function repoName(repo: string | undefined): string {
  return (repo ?? '').split('/').filter(Boolean).pop() ?? ''
}

export function NotesPanel(): JSX.Element {
  const { notes, explorer } = useServices()
  const list = notes.current.value
  const scope = notes.scope.value
  const joined = notes.ids.value.length > 1
  const empty = list.length === 0
  const choice = (id: 'worktree' | 'group', label: string) => (
    <label class={scope === id ? 'on' : ''}>
      <input
        type="radio"
        name="notes-scope"
        value={id}
        checked={scope === id}
        onChange={() => {
          notes.scope.value = id
        }}
      />
      {label}
    </label>
  )
  return (
    <div class="notes">
      <div class="notes-bar">
        <h3 class="notes-count">Notes · {list.length}</h3>
        {notes.grouped.value && (
          <div class="seg" role="radiogroup" aria-label="Notes scope">
            {choice('worktree', 'This worktree')}
            {choice('group', 'Whole group')}
          </div>
        )}
        <span class="sp" />
        <span class="notes-msg" role="status">
          {notes.copyMessage.value}
        </span>
        <button type="button" class="btn sm pri" disabled={empty} onClick={() => void notes.copyPrompt()}>
          Copy as prompt
        </button>
        <button type="button" class="btn sm" disabled={empty} onClick={() => void notes.closeShown()}>
          Close round
        </button>
      </div>
      {empty ? (
        <p class="empty">
          No notes yet. Click the + beside a line, in the code or in a diff. Press c in the code to add a note
          on the line of the cursor.
        </p>
      ) : (
        <ul class="nl2">
          {list.map((n) => (
            <NoteRow
              key={`${n.worktree}|${n.id}`}
              note={n}
              prefix={joined ? repoName(explorer.worktree(n.worktree)?.repo) : ''}
            />
          ))}
        </ul>
      )}
    </div>
  )
}
