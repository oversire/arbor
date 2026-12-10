import type { JSX } from 'preact'
import { useServices } from './registry'

// One button for each view of the side bar. A press on the open view closes the side bar.
export function ActivityBar(): JSX.Element {
  const { registry, store } = useServices()
  const views = registry.views('side')
  const open = store.panels.value.side
  return (
    <nav class="wb-act" aria-label="Views">
      {views.map((v) => {
        const on = open && store.sideView.value === v.id
        return (
          <button
            key={v.id}
            type="button"
            class="act"
            title={v.title}
            aria-label={v.title}
            aria-pressed={on}
            onClick={() => {
              if (on) store.toggle('side')
              else {
                store.sideView.value = v.id
                if (!open) store.toggle('side')
              }
            }}
          >
            {v.icon && (
              <svg
                width="22"
                height="22"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="1.8"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <path d={v.icon} />
              </svg>
            )}
          </button>
        )
      })}
    </nav>
  )
}
