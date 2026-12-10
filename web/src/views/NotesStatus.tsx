import type { JSX } from 'preact'
import { useServices } from '../workbench/registry'

export function NotesStatus(): JSX.Element {
  const { notes, store } = useServices()
  const n = notes.count.value
  return (
    <button
      type="button"
      class="status-btn"
      title="Show the notes"
      onClick={() => {
        store.bottomView.value = 'notes'
        if (!store.panels.value.bottom) store.toggle('bottom')
      }}
    >
      {n} {n === 1 ? 'note' : 'notes'}
    </button>
  )
}
