import type { JSX } from 'preact'
import { ExplorerIcon } from './ExplorerIcon'
import type { ExplorerModel, Row } from './explorerModel'

// A change mark has a letter and a shape, so color is not the only signal.
const MARKS: Record<string, { shape: string; label: string }> = {
  M: { shape: '●', label: 'Modified' },
  A: { shape: '+', label: 'Added' },
  D: { shape: '−', label: 'Deleted' },
  R: { shape: '→', label: 'Renamed' },
  '?': { shape: '◌', label: 'Untracked' },
}

export function ExplorerRow(props: {
  row: Row
  id: string
  selected: boolean
  model: ExplorerModel
}): JSX.Element {
  const { row, id, selected, model } = props
  const n = row.node
  const mark = n.status ? MARKS[n.status] : undefined
  const cls = ['trow', selected ? 'sel' : '', n.gone ? 'dim' : '', n.ignored ? 'ign' : '']
  return (
    <div
      id={id}
      class={cls.filter(Boolean).join(' ')}
      role="treeitem"
      tabIndex={-1}
      aria-level={row.depth + 1}
      aria-expanded={n.expandable ? row.expanded : undefined}
      aria-selected={selected}
      style={{ paddingLeft: `${row.depth * 14 + 6}px` }}
      onClick={() => void model.activate(n, true)}
      onDblClick={() => {
        if (model.targetFor(n)) void model.activate(n, false)
      }}
      onKeyDown={() => undefined}
    >
      <span class="chev" aria-hidden="true">
        {n.expandable ? (row.expanded ? '▾' : '▸') : ''}
      </span>
      <ExplorerIcon node={n} open={row.expanded} />
      <span class="nm">{n.name}</span>
      {n.gone && <span class="vh"> (gone)</span>}
      {n.main && <span class="vh"> (main checkout)</span>}
      {n.readOnly && <span class="meta">read-only</span>}
      {n.detail && <span class="meta brc">{n.detail}</span>}
      {n.changed > 0 && (
        <span class="tcnt" title={`${n.changed} changed`}>
          {n.changed}
          <span class="vh"> changed</span>
        </span>
      )}
      {mark && n.status && (
        <span class={`sl st-${n.status === '?' ? 'U' : n.status}`} title={mark.label}>
          <span aria-hidden="true">
            {n.status} {mark.shape}
          </span>
          <span class="vh">{mark.label}</span>
        </span>
      )}
    </div>
  )
}
