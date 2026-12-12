import type { JSX } from 'preact'
import { cellItems } from '../../codemap/marks'
import { ROOT_ID, type TreemapItem, treemapItems } from '../../codemap/sections'
import { languageOf } from '../../codemap/symbols'
import type { Marks, ShowSection } from '../../codemap/types'
import type { Loadable } from '../../state/store'
import { useServices } from '../../workbench/registry'
import { sideButton } from './history'
import { MapBody, waiting } from './MapBody'
import { MapCrumb } from './MapCrumb'
import { MAP_TAB_BODY, MapTabs, mapTabId } from './MapTabs'
import { MarkKindChips } from './MarkKindChips'
import { MarksBar } from './MarksBar'
import type { MapModel } from './model'
import { RisksBody } from './RisksBody'
import { RootFiles } from './RootFiles'
import { ScopeSwitch } from './ScopeSwitch'
import { Treemap } from './Treemap'

const HEIGHT_OFF = 104
const HEIGHT_ON = 170
const HEIGHT_CALLS = 120

function Empty(props: { text: string }): JSX.Element {
  return <p class="empty mpad">{props.text}</p>
}

// The cells of the zoom section. At the root, the sections show before the marks load.
function itemsOf(level: Loadable<Marks>, root: boolean, sections: readonly ShowSection[]): TreemapItem[] {
  if (level.state === 'ready') return cellItems(level.value.cells, root)
  return root ? treemapItems(sections) : []
}

// The part below the treemap: the root files, the folder lens text or the body of the tab.
function bodyOf(rootFiles: boolean, folders: boolean, path: string, view: 'calls' | 'map'): JSX.Element {
  if (rootFiles) return <RootFiles />
  if (folders)
    return (
      <Empty
        text={`No ${languageOf(path)} index yet, so the map shows folders only. Functions and calls come with an indexer.`}
      />
    )
  return <MapBody view={view} />
}

// The treemap of the zoom section, or the load state of its marks.
function treemapOf(
  map: MapModel,
  level: Loadable<Marks>,
  sections: readonly ShowSection[],
  height: number,
): JSX.Element {
  const zoom = map.zoom.value
  const root = zoom === ROOT_ID
  const items = itemsOf(level, root, sections)
  if (items.length === 0 && level.state !== 'ready')
    return waiting(level, () => map.reload(), 'Loading the section.')
  const name = sections.find((s) => s.id === zoom)?.name ?? zoom
  const pick = (it: TreemapItem) => {
    if (it.kind === 'file') map.pinFile(it.id)
    else if (it.kind === 'files') map.showRootFiles()
    else map.zoomTo(it.id)
  }
  return (
    <Treemap
      items={items}
      height={height}
      label={root ? 'Sections, sized by lines' : `${name}: sections and files, sized by lines`}
      current={map.cellOf()}
      onPick={pick}
    />
  )
}

// The part of the Calls and Map tabs: the scope, the crumb, the treemap of the zoom section and the body.
function MapPart(props: { sections: readonly ShowSection[]; folders: boolean; path: string }): JSX.Element {
  const { map, marks } = useServices()
  const { sections, folders } = props
  const view = map.view.value === 'map' ? 'map' : 'calls'
  const level = marks.level.value
  const on = marks.on.value && !folders
  const height = view === 'calls' ? HEIGHT_CALLS : on ? HEIGHT_ON : HEIGHT_OFF
  return (
    <>
      {!folders && <ScopeSwitch />}
      {!folders && view === 'map' && <MarksBar />}
      <MapCrumb folders={folders} />
      {view === 'map' && on && level.state === 'ready' && (
        <MarkKindChips counts={marks.visible(level.value.kinds)} />
      )}
      {treemapOf(map, level, sections, height)}
      {bodyOf(map.rootFiles.value, folders, props.path, view)}
    </>
  )
}

// The code map of the panel: the Calls, Map and Risks tabs and the body of the tab. The Risks tab shows only the
// findings of the worktree.
export function CodeMap(): JSX.Element {
  const { map, store } = useServices()
  const focus = store.focus.value
  if (!focus) return <Empty text="Open a file. The map follows the editor." />
  if (!focus.worktree) return <Empty text="This file is not in a repo, so it has no map." />
  const show = map.show.value
  if (show.state !== 'ready') return waiting(show, () => map.reload(), 'Loading the map.')
  const { sections, indexers } = show.value
  const folders = indexers.length === 0
  const view = map.view.value
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: the mouse side buttons are a short way; the head buttons and Alt+arrows do the same
    <div
      class="cmap"
      onMouseDown={(e) => sideButton(map, e, false)}
      onMouseUp={(e) => sideButton(map, e, true)}
    >
      {!folders && <MapTabs />}
      <div
        class="mtabbody"
        {...(folders ? {} : { role: 'tabpanel', id: MAP_TAB_BODY, 'aria-labelledby': mapTabId(view) })}
      >
        {!folders && view === 'risks' ? (
          <RisksBody />
        ) : (
          <MapPart sections={sections} folders={folders} path={focus.path ?? ''} />
        )}
      </div>
    </div>
  )
}
