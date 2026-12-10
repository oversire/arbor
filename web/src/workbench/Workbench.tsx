import type { JSX } from 'preact'
import { ActivityBar } from './ActivityBar'
import { EditorArea } from './EditorArea'
import { Palette } from './Palette'
import { Panel } from './Panel'
import { useServices } from './registry'
import { Split } from './Split'
import { StatusBar } from './StatusBar'
import { TitleBar } from './TitleBar'

// The places: title bar, activity bar, side bar, editor area, right panel, bottom panel and status bar.
// A place with no view, or a place that the user closed, is hidden.
export function Workbench(): JSX.Element {
  const { registry, store } = useServices()
  const panels = store.panels.value
  const none = (place: 'side' | 'right' | 'bottom') => registry.views(place).length === 0 || !panels[place]
  return (
    <div class="wb">
      <TitleBar />
      <div class="wb-main">
        <ActivityBar />
        <Split
          id="side"
          axis="x"
          side="start"
          def={280}
          min={180}
          max={520}
          hidden={none('side')}
          label="side bar"
        >
          <Panel place="side" />
          <Split
            id="right"
            axis="x"
            side="end"
            def={360}
            min={240}
            max={640}
            hidden={none('right')}
            label="right panel"
          >
            <Split
              id="bottom"
              axis="y"
              side="end"
              def={220}
              min={100}
              max={520}
              hidden={none('bottom')}
              label="bottom panel"
            >
              <EditorArea />
              <Panel place="bottom" />
            </Split>
            <Panel place="right" />
          </Split>
        </Split>
      </div>
      <StatusBar />
      <Palette />
    </div>
  )
}
