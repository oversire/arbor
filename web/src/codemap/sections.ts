import type { LayoutItem, ShowSection } from './types'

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

export type TreemapItem = LayoutItem & { name: string; changed: number }

// The cells of the treemap: the children of the root section, plus the files of the root itself.
export function treemapItems(sections: readonly ShowSection[]): TreemapItem[] {
  const root = sections.find((s) => s.parent === '')
  if (!root) return []
  const items: TreemapItem[] = []
  let sum = 0
  for (const s of sections) {
    if (s.parent !== root.id) continue
    items.push({ id: s.id, name: s.name, value: s.lines, changed: s.changed })
    sum += s.lines
  }
  const own = root.lines - sum
  if (own > 0) items.push({ id: root.id, name: ROOT_FILES, value: own, changed: 0 })
  return items
}

// The cell that holds a section: the section itself, or its ancestor below the root.
export function topSection(sections: readonly ShowSection[], id: string | undefined): string | undefined {
  if (id === undefined) return undefined
  const byId = new Map(sections.map((s) => [s.id, s]))
  let cur = byId.get(id)
  for (let hops = 0; cur && hops <= sections.length; hops++) {
    const parent = byId.get(cur.parent)
    if (!parent || parent.parent === '') return cur.id
    cur = parent
  }
  return undefined
}

// The section of a file in a folder lens: its directory. Gives undefined when no section has this id.
export function folderSection(sections: readonly ShowSection[], path: string): string | undefined {
  const slash = path.lastIndexOf('/')
  const dir = slash < 0 ? '.' : path.slice(0, slash)
  return sections.some((s) => s.id === dir) ? dir : undefined
}
