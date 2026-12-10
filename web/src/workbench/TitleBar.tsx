import type { JSX } from 'preact'
import { formatKeys } from '../commands/commands'
import { useServices } from './registry'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform)

export function TitleBar(): JSX.Element {
  const { store, registry, explorer, palette, ops } = useServices()
  const panels = store.panels.value
  const toggles = [
    { place: 'bottom', label: 'Bottom panel', has: registry.views('bottom').length > 0 },
    { place: 'right', label: 'Right panel', has: registry.views('right').length > 0 },
  ] as const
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
        .filter((t) => t.has)
        .map((t) => (
          <button
            key={t.place}
            type="button"
            class="xbtn"
            aria-pressed={panels[t.place]}
            onClick={() => store.toggle(t.place)}
          >
            {t.label}
          </button>
        ))}
    </header>
  )
}
