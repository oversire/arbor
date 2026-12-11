import type { JSX } from 'preact'
import { formatKeys } from '../../commands/commands'
import { BACK_KEYS, FORWARD_KEYS } from '../../commands/map'
import { useServices } from '../../workbench/registry'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform)

// Back and forward through the steps of the code map.
export function HistoryButtons(): JSX.Element {
  const { map } = useServices()
  return (
    <span class="mhist">
      <button
        type="button"
        class="hbtn"
        aria-label="Back"
        title={`Back (${formatKeys(BACK_KEYS, MAC)})`}
        disabled={!map.history.canBack.value}
        onClick={() => map.back()}
      >
        ←
      </button>
      <button
        type="button"
        class="hbtn"
        aria-label="Forward"
        title={`Forward (${formatKeys(FORWARD_KEYS, MAC)})`}
        disabled={!map.history.canForward.value}
        onClick={() => map.forward()}
      >
        →
      </button>
    </span>
  )
}
