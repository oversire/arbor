import type { LayoutItem, MarkCount, ShowSection } from './types'

// The 7 Okabe-Ito colors other than black. The mock uses a darker yellow for the text contrast.
export const SECTION_COLORS = [
  '#0072B2',
  '#E69F00',
  '#009E73',
  '#CC79A7',
  '#56B4E9',
  '#D55E00',
  '#B8A600',
] as const

// The color of a section comes from a hash of its id, so it does not move when a section grows.
export function sectionColor(id: string): string {
  let h = 0x811c9dc5
  for (let i = 0; i < id.length; i++) h = Math.imul(h ^ id.charCodeAt(i), 0x01000193)
  return SECTION_COLORS[(h >>> 0) % SECTION_COLORS.length] ?? SECTION_COLORS[0]
}

export const ROOT_FILES = 'Root files'
// The id of the root section. It is also the id of the "Root files" cell.
export const ROOT_ID = '.'

export type TreemapItem = LayoutItem & {
  name: string
  changed: number
  kind?: 'section' | 'file' | 'files'
  marks?: readonly MarkCount[]
}

// The cells of the root before the marks load: the children of the root section, plus the files of the root itself.
export function treemapItems(sections: readonly ShowSection[]): TreemapItem[] {
  const root = sections.find((s) => s.parent === '')
  if (!root) return []
  const items: TreemapItem[] = []
  let sum = 0
  for (const s of sections) {
    if (s.parent !== root.id) continue
    items.push({ id: s.id, name: s.name, value: s.lines, changed: s.changed, kind: 'section' })
    sum += s.lines
  }
  const own = root.lines - sum
  if (own > 0) items.push({ id: root.id, name: ROOT_FILES, value: own, changed: 0, kind: 'files' })
  return items
}

// The child of zoom on the path to id. It gives zoom when id is zoom, and undefined when id is not under zoom.
export function childOn(
  sections: readonly ShowSection[],
  zoom: string,
  id: string | undefined,
): string | undefined {
  if (id === undefined) return undefined
  const byId = new Map(sections.map((s) => [s.id, s]))
  let cur = byId.get(id)
  for (let hops = 0; cur && hops <= sections.length; hops++) {
    if (cur.id === zoom || cur.parent === zoom) return cur.id
    cur = byId.get(cur.parent)
  }
  return undefined
}

// The cell that holds a section: the section itself, or its ancestor below the root.
export function topSection(sections: readonly ShowSection[], id: string | undefined): string | undefined {
  const root = sections.find((s) => s.parent === '')
  return root ? childOn(sections, root.id, id) : undefined
}

// The chain of sections from the root to id, for the crumb. It is empty when no section has this id.
export function sectionPath(sections: readonly ShowSection[], id: string): ShowSection[] {
  const byId = new Map(sections.map((s) => [s.id, s]))
  const out: ShowSection[] = []
  let cur = byId.get(id)
  for (let hops = 0; cur && hops <= sections.length; hops++) {
    out.unshift(cur)
    cur = byId.get(cur.parent)
  }
  return out
}

// The section of a file in a folder lens: its directory. Gives undefined when no section has this id.
export function folderSection(sections: readonly ShowSection[], path: string): string | undefined {
  const slash = path.lastIndexOf('/')
  const dir = slash < 0 ? '.' : path.slice(0, slash)
  return sections.some((s) => s.id === dir) ? dir : undefined
}
