import { Fragment, type JSX } from 'preact'
import { ROOT_FILES, ROOT_ID, sectionPath } from '../../codemap/sections'
import { shortId } from '../../codemap/symbols'
import type { ShowSection } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import type { MapModel } from './model'

type Part = { key: string; text: string; zoom?: string }

// The sections of the crumb: the path to the zoom, and below it the path to the focus section.
function sectionsOf(
  sections: readonly ShowSection[],
  zoom: string,
  focus: string | undefined,
): ShowSection[] {
  const toZoom = sectionPath(sections, zoom)
  if (focus === undefined) return toZoom
  const toFocus = sectionPath(sections, focus)
  return toFocus.some((s) => s.id === zoom) ? toFocus : toZoom
}

// The parts after the worktree: the sections to the zoom or the focus, then the file and the symbol.
function innerParts(map: MapModel, path: string | undefined): Part[] {
  if (map.rootFiles.value) return [{ key: 'files', text: ROOT_FILES }]
  const scope = map.effectiveScope.value
  const show = map.show.value
  const sections = show.state === 'ready' ? show.value.sections : []
  const symbol = map.focusSymbol.value
  const focusSection = scope === 'change' ? undefined : map.focusSection.value
  const parts: Part[] = sectionsOf(sections, map.zoom.value, focusSection)
    .filter((s) => s.parent !== '')
    .map((s) => ({ key: s.id, text: s.name, zoom: s.id }))
  const file = scope === 'file' || scope === 'symbol' ? path?.split('/').pop() : undefined
  if (file) parts.push({ key: 'file', text: file })
  if (scope === 'symbol' && symbol) parts.push({ key: 'symbol', text: shortId(symbol) })
  return parts
}

// The place of the focus. The worktree and each section are buttons that zoom the treemap there.
export function MapCrumb(props: { folders: boolean }): JSX.Element {
  const { map, store, explorer } = useServices()
  const focus = store.focus.value
  const wt = focus ? explorer.worktree(focus.worktree) : undefined
  const parts: Part[] = [
    { key: ROOT_ID, text: wt?.name ?? focus?.worktree ?? '', zoom: ROOT_ID },
    ...innerParts(map, focus?.path),
  ]
  const last = parts.length - 1
  const place = map.history.place.value
  return (
    <nav class="mcrumb" aria-label="Map place">
      <span class="mcp">
        {parts.map((p, i) => (
          <Fragment key={p.key}>
            {i > 0 && ' › '}
            {p.zoom === undefined ? (
              <span aria-current={i === last ? 'page' : undefined}>{p.text}</span>
            ) : (
              <button
                type="button"
                class="mcb"
                aria-current={i === last ? 'page' : undefined}
                title={`Show ${p.text} in the treemap`}
                onClick={() => map.zoomTo(p.zoom ?? ROOT_ID)}
              >
                {p.text}
              </button>
            )}
          </Fragment>
        ))}
        {props.folders && ' · Folders lens'}
        {wt && !wt.main && wt.branch && <span class="meta"> · {wt.branch}</span>}
      </span>
      {place.size > 1 && (
        <span class="meta mstep">
          step {place.at} of {place.size}
        </span>
      )}
    </nav>
  )
}
