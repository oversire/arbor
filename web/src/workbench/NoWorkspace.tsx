import type { JSX } from 'preact'
import { addChoices, shortPath, type WorkspacesModel } from '../state/workspaces'

// The page of a folder that is not in a workspace: it offers each parent folder to add.
export function NoWorkspace(props: { path: string; model: WorkspacesModel; home: string }): JSX.Element {
  const { path, model, home } = props
  const choices = addChoices(path, home)
  const add = async (folder: string) => {
    if (await model.add(folder)) window.location.reload()
  }
  return (
    <main class="hub-page">
      <h1>This folder is not in a workspace</h1>
      <p class="mono ws-path">{shortPath(path, home)}</p>
      {model.message.value !== '' && (
        <p class="err" role="alert">
          {model.message.value}
        </p>
      )}
      <div class="wschoices">
        {choices.map((folder) => (
          <button key={folder} type="button" class="btn" title={folder} onClick={() => void add(folder)}>
            Add {shortPath(folder, home)}
          </button>
        ))}
      </div>
      <p>
        <a href="/">All workspaces</a>
      </p>
    </main>
  )
}
