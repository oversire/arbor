import type { JSX } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import type { WorkspaceRow } from '../api/types'
import { addressPath } from '../state/url'
import { shortPath, type WorkspacesModel } from '../state/workspaces'

const WORKER: Record<WorkspaceRow['worker'], { shape: string; text: string }> = {
  stopped: { shape: '○', text: 'stopped' },
  starting: { shape: '◌', text: 'starting' },
  running: { shape: '●', text: 'running' },
  indexing: { shape: '◐', text: 'indexing' },
  crashed: { shape: '✕', text: 'crashed' },
  unknown: { shape: '?', text: 'unknown' },
}

function ago(iso: string | undefined): string {
  if (!iso) return 'never'
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return 'never'
  const d = Date.now() - t
  if (d < 60_000) return 'now'
  if (d < 3_600_000) return `${Math.floor(d / 60_000)} min ago`
  if (d < 86_400_000) return `${Math.floor(d / 3_600_000)} h ago`
  const days = Math.floor(d / 86_400_000)
  return days === 1 ? 'yesterday' : `${days} days ago`
}

// The home page of the hub: the workspace list, with Add and Remove. It has no workbench.
export function WorkspaceList(props: { model: WorkspacesModel; home: string }): JSX.Element {
  const { model, home } = props
  const [folder, setFolder] = useState('')
  const [remove, setRemove] = useState<string | undefined>(undefined)
  useEffect(() => {
    void model.load()
  }, [model])

  const state = model.list.value
  const rows = state.state === 'ready' ? state.value : []
  const submit = async (e: Event) => {
    e.preventDefault()
    const path = folder.trim()
    if (!path) return
    if (await model.add(path)) setFolder('')
  }
  const pressRemove = async (root: string) => {
    if (remove !== root) {
      setRemove(root)
      return
    }
    setRemove(undefined)
    await model.remove(root)
  }

  return (
    <main class="hub-page">
      <h1>Workspaces</h1>
      {model.message.value !== '' && (
        <p class="err" role="alert">
          {model.message.value}
        </p>
      )}
      {state.state === 'loading' && rows.length === 0 && <p class="empty">Loading the workspaces.</p>}
      {state.state === 'error' && (
        <p class="err" role="alert">
          {state.error.message}
        </p>
      )}
      {rows.length > 0 && (
        <table class="wstable">
          <thead>
            <tr>
              <th class="wsth">Workspace</th>
              <th class="wsth">Repos</th>
              <th class="wsth">Worktrees</th>
              <th class="wsth">Worker</th>
              <th class="wsth">Last use</th>
              <th class="wsth">
                <span class="vh">Remove</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((w) => {
              const worker = WORKER[w.worker] ?? WORKER.unknown
              const confirming = remove === w.root
              return (
                <tr key={w.root}>
                  <td class="wstd">
                    <a href={addressPath(w.root, home)} title={w.root}>
                      {shortPath(w.root, home)}
                    </a>
                  </td>
                  <td class="wstd">{w.repos}</td>
                  <td class="wstd">{w.worktrees}</td>
                  <td class="wstd">
                    <span class="ws-worker">
                      <span aria-hidden="true">{worker.shape}</span> {worker.text}
                    </span>
                  </td>
                  <td class="wstd">
                    {w.last_used_at ? (
                      <time dateTime={w.last_used_at} title={w.last_used_at}>
                        {ago(w.last_used_at)}
                      </time>
                    ) : (
                      'never'
                    )}
                  </td>
                  <td class="wstd">
                    <button
                      type="button"
                      class={confirming ? 'btn sm warn' : 'btn sm'}
                      onClick={() => void pressRemove(w.root)}
                      onBlur={() => {
                        if (confirming) setRemove(undefined)
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Escape') {
                          e.preventDefault()
                          setRemove(undefined)
                        }
                      }}
                    >
                      {confirming
                        ? `Remove ${shortPath(w.root, home)} from the list? No files change.`
                        : 'Remove'}
                    </button>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
      {state.state === 'ready' && rows.length === 0 && (
        <p class="empty">No workspaces. Add a folder to start.</p>
      )}
      <form
        class="wsform"
        onSubmit={(e) => {
          void submit(e)
        }}
      >
        <label class="wsform-label">
          <span>Add a folder</span>
          <input
            class="wsform-input"
            type="text"
            value={folder}
            placeholder="/path/to/folder"
            onInput={(e) => setFolder(e.currentTarget.value)}
          />
        </label>
        <button type="submit" class="btn" disabled={folder.trim() === ''}>
          Add
        </button>
      </form>
    </main>
  )
}
