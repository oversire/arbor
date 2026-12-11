import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { FollowButton } from './FollowButton'
import { HistoryButtons } from './HistoryButtons'

// The controls in the head of the panel: back and forward, open in a tab, Follow or Pinned, and hide.
export function CodeMapActions(): JSX.Element {
  const { map, store } = useServices()
  return (
    <>
      <HistoryButtons />
      <button
        type="button"
        class="xi"
        aria-label="Open the code map in a tab"
        title="Open the code map in a tab"
        onClick={() => map.openTab('map')}
      >
        ⤢
      </button>
      <FollowButton />
      <button type="button" class="xi" aria-label="Hide the code map" onClick={() => store.toggle('right')}>
        ×
      </button>
    </>
  )
}
