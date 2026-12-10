import type { JSX } from 'preact'
import { useServices } from './registry'

// Tells that the open file has text that is not saved.
export function EditStatus(): JSX.Element | null {
  const { store, edit } = useServices()
  const id = store.active.value
  const s = id === undefined ? undefined : edit.edits.value.get(id)
  if (!s) return null
  return (
    <span class="badge" role="status">
      {s.dirty ? '● not saved' : '✎ editing'}
    </span>
  )
}
