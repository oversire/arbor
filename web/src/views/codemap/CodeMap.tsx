import type { JSX } from 'preact'
import { cellItems } from '../../codemap/marks'
import { ROOT_ID, type TreemapItem, treemapItems } from '../../codemap/sections'
import { languageOf } from '../../codemap/symbols'
import type { Marks, ShowSection } from '../../codemap/types'
import type { Loadable } from '../../state/store'
import { useServices } from '../../workbench/registry'
import { MapBody, waiting } from './MapBody'
import { MapCrumb } from './MapCrumb'
import { MarkKindChips } from './MarkKindChips'
import { MarksBar } from './MarksBar'
import { ScopeSwitch } from './ScopeSwitch'
import { Treemap } from './Treemap'

const HEIGHT_OFF = 104
const HEIGHT_ON = 170
const HEIGHT_WIDE = 260

function Empty(props: { text: string }): JSX.Element {
  return <p class="empty mpad">{props.text}</p>
}

// The cells of the zoom section. At the root, the sections show before the marks load.
function itemsOf(level: Loadable<Marks>, root: boolean, sections: readonly ShowSection[]): TreemapItem[] {
  if (level.state === 'ready') return cellItems(level.value.cells, root)
  return root ? treemapItems(sections) : []
}

function heightOf(wide: boolean, on: boolean): number {
  if (wide) return HEIGHT_WIDE
  return on ? HEIGHT_ON : HEIGHT_OFF
}

// The code map: the scope, the marks, the crumb, the treemap of the zoom section and the body.
export function CodeMap(props: { wide?: boolean }): JSX.Element {
  const { map, marks, store } = useServices()
  const focus = store.focus.value
  if (!focus) return <Empty text="Open a file. The map follows the editor." />
  if (!focus.worktree) return <Empty text="This file is not in a repo, so it has no map." />
  const show = map.show.value
  if (show.state !== 'ready') return waiting(show, () => map.reload(), 'Loading the map.')
  const { sections, indexers } = show.value
  const folders = indexers.length === 0
  const zoom = map.zoom.value
  const root = zoom === ROOT_ID
  const level = marks.level.value
  const on = marks.on.value && !folders
  const items = itemsOf(level, root, sections)
  const height = heightOf(props.wide ?? false, on)
  const name = sections.find((s) => s.id === zoom)?.name ?? zoom
  const pick = (it: TreemapItem) => {
    if (it.kind === 'file') map.pinFile(it.id)
    else if (it.kind === 'files') map.pinSection(ROOT_ID)
    else map.zoomTo(it.id)
  }
  return (
    <div class={props.wide ? 'cmap wide' : 'cmap'}>
      {!folders && (
        <>
          <ScopeSwitch />
          <MarksBar />
        </>
      )}
      <MapCrumb folders={folders} />
      {on && level.state === 'ready' && <MarkKindChips counts={marks.visible(level.value.kinds)} />}
      {items.length > 0 || level.state === 'ready' ? (
        <Treemap
          items={items}
          height={height}
          label={root ? 'Sections, sized by lines' : `${name}: sections and files, sized by lines`}
          current={map.cellOf()}
          onPick={pick}
        />
      ) : (
        waiting(level, () => map.reload(), 'Loading the section.')
      )}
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
