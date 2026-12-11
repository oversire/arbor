import type { JSX } from 'preact'
import type { OutlineRow } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { FactChips } from './FactChips'
import { tagsOf } from './outlineTree'

type Props = {
  row: OutlineRow
  // The key of the row in the open state: the path of ids joined by "/".
  path: string
  // The section of the tree. A row of another section shows its section name.
  home?: string
  // The mark of a row that has no twisty: "↑" for a caller, "•" for a change.
  lead?: string
  level?: number
  open?: boolean
  // True when the callees of the row are in the tree or in the cache.
  loaded?: boolean
}

export function MapRow(props: Props): JSX.Element {
  const { map } = useServices()
  const { row, path, home, lead = '', level = row.depth, open = false, loaded = false } = props
  const expandable = lead === '' && row.children > 0 && !row.cycle && !row.outside
  const toggle = () => {
    if (open || loaded) map.toggleRow(path, open)
    else void map.expandRow(path, row)
  }
  const mark = row.outside ? '↗' : lead
  const sel = map.selected.value === path
  return (
    // biome-ignore lint/a11y/useFocusableInteractive: the buttons inside the item take the focus
    <div
      class={`mrow${row.change ? ' c' : ''}${row.outside ? ' x' : ''}${sel ? ' sel' : ''}`}
      role="treeitem"
      aria-selected={sel ? 'true' : undefined}
      aria-level={level + 1}
      aria-expanded={expandable ? open : undefined}
      style={`--d:${level}`}
    >
      {expandable ? (
        <button
          type="button"
          class="mtw"
          aria-expanded={open}
          aria-label={`${open ? 'Close' : 'Open'} ${row.name}`}
          onClick={toggle}
        >
          {open ? '▾' : '▸'}
        </button>
      ) : (
        <span class="mtw" aria-hidden="true">
          {mark}
        </span>
      )}
      <button type="button" class="mgo" onClick={() => map.gotoRow(row, path)}>
        <code class="fn">{row.name}</code>
        {tagsOf(row, home).map((t) => (
          <span key={t.text} class={`osc${t.cls ? ` ${t.cls}` : ''}`} title={t.title ?? ''}>
            {t.text}
          </span>
        ))}
        {row.purpose && <span class="pu">{row.purpose}</span>}
        <FactChips facts={row.facts} />
      </button>
    </div>
  )
}
