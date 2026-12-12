import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { tabListKeys } from '../../workbench/roving'

const TABS = [
  { view: 'calls', label: 'Calls' },
  { view: 'map', label: 'Map' },
] as const

// The id of a tab and of the panel body, for aria-controls and aria-labelledby.
export const MAP_TAB_BODY = 'map-tab-body'
export const mapTabId = (view: string) => `map-tab-${view}`

// The Calls and Map tabs of the panel. The arrow keys move between them. A key with a modifier passes, so
// Alt+Left still goes back.
export function MapTabs(): JSX.Element {
  const { map } = useServices()
  const now = map.view.value === 'map' ? 'map' : 'calls'
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return
    tabListKeys(e)
  }
  return (
    <div class="mtabs" role="tablist" aria-label="Map view" onKeyDown={onKeyDown}>
      {TABS.map((t) => (
        <button
          key={t.view}
          type="button"
          role="tab"
          id={mapTabId(t.view)}
          aria-selected={now === t.view}
          aria-controls={MAP_TAB_BODY}
          tabIndex={now === t.view ? 0 : -1}
          onClick={() => map.setView(t.view)}
        >
          {t.label}
        </button>
      ))}
    </div>
  )
}
