import type { JSX } from 'preact'
import { useServices, type View } from './registry'
import { tabListKeys } from './roving'

// The views of one place. A place with two or more views shows tabs, except the side bar: the activity bar picks its view.
export function Panel(props: { place: View['place'] }): JSX.Element {
  const { registry, store } = useServices()
  const { place } = props
  const views = registry.views(place)
  const signal = place === 'side' ? store.sideView : place === 'right' ? store.rightView : store.bottomView
  const active = views.find((v) => v.id === signal.value) ?? views[0]
  const View = active?.component
  const Actions = active?.actions
  return (
    <section class={`panel panel-${place}`} aria-label={active?.title ?? place}>
      {place !== 'side' && active && (
        <div class="panel-head">
          {views.length > 1 ? (
            <div class="panel-tabs" role="tablist" aria-label={`${place} views`} onKeyDown={tabListKeys}>
              {views.map((v) => (
                <button
                  key={v.id}
                  type="button"
                  role="tab"
                  aria-selected={v.id === active.id}
                  tabIndex={v.id === active.id ? 0 : -1}
                  onClick={() => {
                    signal.value = v.id
                  }}
                >
                  {v.title}
                </button>
              ))}
            </div>
          ) : (
            <h2 class="panel-title">{active.title}</h2>
          )}
          {Actions && (
            <div class="panel-actions">
              <Actions />
            </div>
          )}
        </div>
      )}
      <div class="panel-body">{View && <View />}</div>
    </section>
  )
}
