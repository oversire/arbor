import type { JSX } from 'preact'
import { formatKeys } from '../commands/commands'
import { useServices } from './registry'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform)

export function TitleBar(): JSX.Element {
  const { store, registry, explorer, palette, ops } = useServices()
  const panels = store.panels.value
  // Each toggle has the names of its views, for example "Notes" or "Code map".
  const toggles = (['bottom', 'right'] as const).map((place) => ({
    place,
    label: registry
      .views(place)
      .map((v) => v.title)
      .join(' · '),
  }))
  return (
    <header class="wb-title">
      <b>Arbor</b>
      <span class="mono root" title={store.root.value?.path ?? ops.root}>
        {store.root.value?.path ?? ops.root}
      </span>
      <button
        type="button"
        class="xcmd"
        aria-label="Commands and files"
        onClick={() => palette.toggle('all')}
      >
        <span>Commands and files</span>
        <kbd>{formatKeys('Mod+K', MAC)}</kbd>
      </button>
      <button type="button" class="xbtn" onClick={() => void explorer.refresh(true)}>
        Rescan
      </button>
      {toggles
        .filter((t) => t.label !== '')
        .map((t) => (
          <button
            key={t.place}
            type="button"
            class="xbtn"
            aria-pressed={panels[t.place]}
            title={`Show or hide the ${t.place} panel`}
            onClick={() => store.toggle(t.place)}
          >
            {t.label}
          </button>
        ))}
    </header>
  )
}
