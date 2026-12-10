import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import type { IndexState } from './model'

const TEXT: Record<Exclude<IndexState, 'none'>, string> = {
  indexed: 'codemap ● indexed',
  indexing: 'codemap ◌ indexing',
  folders: 'codemap ○ folders only',
  error: 'codemap ✕ not available',
}

// The index state of the code map in the status bar.
export function MapStatus(): JSX.Element | null {
  const { map } = useServices()
  const state = map.indexState.value
  if (state === 'none') return null
  return (
    <button type="button" class="status-btn" title="Show the code map" onClick={() => map.reveal()}>
      {TEXT[state]}
    </button>
  )
}
