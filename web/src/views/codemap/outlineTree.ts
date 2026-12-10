import type { OutlineRow } from '../../codemap/types'

// One visible line of the call tree. level is the depth on screen. key is the path of ids joined by "/".
export type TreeRow = {
  key: string
  level: number
  row: OutlineRow
  expandable: boolean
  open: boolean
  // True when the callees of the row are in the tree or in the cache of loaded rows.
  loaded: boolean
}

type Node = { row: OutlineRow; kids: Node[] }

export const OPEN_DEPTH = 1

// Builds the tree from the pre-order rows. A row is the child of the nearest row above it with a lower depth.
function forest(rows: readonly OutlineRow[]): Node[] {
  const roots: Node[] = []
  const path: Node[] = []
  for (const row of rows) {
    const node: Node = { row, kids: [] }
    path.length = Math.min(path.length, row.depth)
    const parent = path[row.depth - 1]
    if (parent) parent.kids.push(node)
    else roots.push(node)
    path[row.depth] = node
  }
  return roots
}

// Gives the lines to draw. Rows above OPEN_DEPTH are open by default. expanded has the choice of the user.
// children has the callees that were loaded for a row id: they show under that row, one level deeper.
export function treeRows(
  rows: readonly OutlineRow[],
  expanded: ReadonlyMap<string, boolean>,
  children: ReadonlyMap<string, readonly OutlineRow[]>,
  prefix = '',
): TreeRow[] {
  const out: TreeRow[] = []
  const emit = (node: Node, level: number, parents: readonly string[]) => {
    const ids = [...parents, node.row.id]
    const key = prefix + ids.join('/')
    const cycle = node.row.cycle || parents.includes(node.row.id)
    const row = cycle === node.row.cycle ? node.row : { ...node.row, cycle }
    const expandable = row.children > 0 && !row.cycle && !row.outside
    const open = expandable && (expanded.get(key) ?? level < OPEN_DEPTH)
    const cached = children.get(row.id)
    const kids = node.kids.length > 0 ? node.kids : cached ? forest(cached) : []
    out.push({ key, level, row, expandable, open, loaded: kids.length > 0 })
    if (!open) return
    for (const kid of kids) emit(kid, level + 1, ids)
  }
  for (const root of forest(rows)) emit(root, 0, [])
  return out
}

export type Tag = { text: string; cls?: string; title?: string }

// The small tags of a row, as text: the section (when it is not the home section), the change, test, outside and cycle.
export function tagsOf(row: OutlineRow, home: string | undefined): Tag[] {
  const tags: Tag[] = []
  if (row.section !== '' && row.section !== home) tags.push({ text: row.section })
  if (row.change) {
    const { kind, added, removed } = row.change
    tags.push({ text: `+${added} −${removed}`, cls: 'cg', title: kind })
  }
  if (row.test) tags.push({ text: 'test' })
  if (row.outside) tags.push({ text: 'outside' })
  if (row.cycle) tags.push({ text: 'cycle ↻' })
  return tags
}
