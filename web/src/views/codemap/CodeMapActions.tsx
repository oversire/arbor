import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'

// The controls in the head of the panel: Follow or Pinned, and hide.
export function CodeMapActions(): JSX.Element {
  const { map, store } = useServices()
  const follow = store.follow.value
  return (
    <>
      <button
        type="button"
        class="fol"
        aria-pressed={follow}
        title={
          follow
            ? 'The map follows the editor. Click to pin it.'
            : 'The map is pinned. Click to follow the editor.'
        }
        onClick={() => map.toggleFollow()}
      >
        {follow ? '● Following' : '○ Pinned'}
      </button>
      <button type="button" class="xi" aria-label="Hide the code map" onClick={() => store.toggle('right')}>
        ×
      </button>
    </>
  )
}
