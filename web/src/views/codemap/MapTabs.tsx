import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { tabListKeys } from '../../workbench/roving'

const TABS = ['calls', 'map', 'risks'] as const

// The id of a tab and of the panel body, for aria-controls and aria-labelledby.
export const MAP_TAB_BODY = 'map-tab-body'
export const mapTabId = (view: string) => `map-tab-${view}`

// The Calls, Map and Risks tabs of the panel. The arrow keys move between them. A key with a modifier passes, so
// Alt+Left still goes back.
export function MapTabs(): JSX.Element {
  const { map, scan } = useServices()
  const now = map.view.value
  const open = scan.openCount.value
  const label = (v: (typeof TABS)[number]) => {
    if (v === 'calls') return { text: 'Calls' }
    if (v === 'map') return { text: 'Map' }
    return open === undefined ? { text: 'Risks' } : { text: `Risks · ${open}`, aria: `Risks, ${open} open` }
  }
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return
    tabListKeys(e)
  }
  return (
    <div class="mtabs" role="tablist" aria-label="Map view" onKeyDown={onKeyDown}>
      {TABS.map((v) => {
        const l = label(v)
        return (
          <button
            key={v}
            type="button"
            role="tab"
            id={mapTabId(v)}
            aria-selected={now === v}
            aria-controls={MAP_TAB_BODY}
            aria-label={l.aria}
            tabIndex={now === v ? 0 : -1}
            onClick={() => map.setView(v)}
          >
            {l.text}
          </button>
        )
      })}
    </div>
  )
}
