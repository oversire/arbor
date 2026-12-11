import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'

// Follow or Pinned: the map follows the editor, or it keeps its focus.
export function FollowButton(): JSX.Element {
  const { map, store } = useServices()
  const follow = store.follow.value
  return (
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
  )
}
