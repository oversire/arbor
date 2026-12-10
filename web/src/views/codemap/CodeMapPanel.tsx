import type { JSX } from 'preact'
import { languageOf } from '../../codemap/symbols'
import type { View } from '../../workbench/registry'
import { useServices } from '../../workbench/registry'
import { CodeMapActions } from './CodeMapActions'
import { MapBody, waiting } from './MapBody'
import { MapCrumb } from './MapCrumb'
import { ScopeSwitch } from './ScopeSwitch'
import { Treemap } from './Treemap'

function Empty(props: { text: string }): JSX.Element {
  return <p class="empty mpad">{props.text}</p>
}

export function CodeMapPanel(): JSX.Element {
  const { map, store } = useServices()
  const focus = store.focus.value
  if (!focus) return <Empty text="Open a file. The map follows the editor." />
  if (!focus.worktree) return <Empty text="This file is not in a repo, so it has no map." />
  const show = map.show.value
  if (show.state !== 'ready') return waiting(show, () => map.reload(), 'Loading the map.')
  const { sections, indexers } = show.value
  const folders = indexers.length === 0
  return (
    <div class="cmap">
      {!folders && <ScopeSwitch />}
      <MapCrumb folders={folders} />
      <Treemap sections={sections} current={map.currentCell()} onPick={(id) => map.pinSection(id)} />
      {folders ? (
        <Empty
          text={`No ${languageOf(focus.path ?? '')} index yet, so the map shows folders only. Functions and calls come with an indexer.`}
        />
      ) : (
        <MapBody />
      )}
    </div>
  )
}

export const codeMapView: View = {
  id: 'codemap',
  place: 'right',
  title: 'Code map',
  component: CodeMapPanel,
  actions: CodeMapActions,
}
