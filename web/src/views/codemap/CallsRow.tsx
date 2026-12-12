import type { JSX } from 'preact'
import { markLabel, signOf } from '../../codemap/marks'
import { qualifierOf } from '../../codemap/symbols'
import type { Finding, MarkKind } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import type { MapModel } from './model'
import {
  type CallsColumn,
  changeCell,
  columnsOf,
  costCell,
  riskCell,
  type TreeRow,
  usedBy,
} from './outlineTree'

// The kinds that show as a badge when the row has no entry.
const BADGE_KINDS = new Set(['source', 'exposure', 'macro', 'seed', 'module', 'alias'])

type Props = {
  row: TreeRow
  columns: readonly CallsColumn[]
  wide: boolean
  focused: boolean
  selected: boolean
  findings?: readonly Finding[] | undefined
}

// The pills of the narrow COST cell: the own kinds with the sign of the change, ↻ for a call in a loop, and •KIND for
// a kind that is only below a closed row. The risk pill ("▲H") comes last.
function pillsOf(
  t: TreeRow,
  kinds: ReadonlySet<MarkKind>,
  findings: readonly Finding[] | undefined,
): JSX.Element {
  const risk = riskCell(findings, true)
  const cols = columnsOf([t.row], kinds).filter((c) => c.kind !== undefined)
  return (
    <span class="cpills">
      {t.inLoop && (
        <span class="cpill s-same" title="Called in a loop">
          ↻
        </span>
      )}
      {cols.map((c) => {
        const kind = c.kind as MarkKind
        const cell = costCell(t.row, kind, t.open, false)
        if (cell.text === '') return null
        const own = cell.text !== '•'
        return (
          <span
            key={c.id}
            class={`cpill s-${cell.state}${cell.strike ? ' strike' : ''}${own ? '' : ' below'}`}
            title={cell.label}
          >
            {own ? `${signOf(cell.state)}${markLabel(kind)}` : `•${markLabel(kind)}`}
          </span>
        )
      })}
      {risk.risk && (
        <span class={`cpill rpill-n rk-${risk.risk}`} role="img" aria-label={risk.label} title={risk.label}>
          {risk.text}
        </span>
      )}
    </span>
  )
}

// The twisty of a row that opens, else a leaf mark.
function twisty(t: TreeRow, map: MapModel): JSX.Element {
  const r = t.row
  if (!t.expandable) {
    return (
      <span class="ctw" aria-hidden="true">
        {r.outside ? '↗' : '·'}
      </span>
    )
  }
  const toggle = () => {
    if (t.open || t.loaded) map.toggleRow(t.key, t.open)
    else void map.expandRow(t.key, r)
  }
  return (
    <button
      type="button"
      class="ctw"
      tabIndex={-1}
      aria-label={`${t.open ? 'Close' : 'Open'} ${r.name}`}
      onClick={toggle}
    >
      {t.open ? '▾' : '▸'}
    </button>
  )
}

// The first cell: the indent, the twisty, and the name button with the badge, the qualifier, ↻ and (n).
function nameCell(t: TreeRow, wide: boolean, map: MapModel): JSX.Element {
  const r = t.row
  const pick = () => {
    if (wide) map.selectRow(t.key, true)
    else map.gotoRow(r, t.key)
  }
  const badge = r.entry ?? (BADGE_KINDS.has(r.kind) ? r.kind : undefined)
  const q = qualifierOf(r.id, r.name)
  return (
    <td class="cname" style={`--d:${t.level}`}>
      <span class="cnw">
        {twisty(t, map)}
        <button
          type="button"
          class="cgo"
          tabIndex={-1}
          title={r.purpose ?? ''}
          onClick={pick}
          onDblClick={wide ? () => map.gotoRow(r, t.key) : undefined}
        >
          {badge && <span class="cbadge">{badge}</span>}
          <span class={r.change?.kind === 'removed' ? 'cfull strike' : 'cfull'}>
            {q && <span class="cq">{q}</span>}
            <span class="cn">{r.name}</span>
          </span>
          {t.inLoop && (
            <span class="cloop" title="Called in a loop">
              ↻
            </span>
          )}
          {t.expandable && !t.open && <span class="ccount">({r.children})</span>}
          {r.cycle && <span class="ccount">cycle</span>}
        </button>
      </span>
    </td>
  )
}

// The CHANGE cell, one cell for each column and the RISK cell.
function costCells(
  t: TreeRow,
  columns: readonly CallsColumn[],
  findings: readonly Finding[] | undefined,
): JSX.Element {
  const risk = riskCell(findings, false)
  const r = t.row
  const change = changeCell(r, t.open)
  return (
    <>
      <td class={`cchg cell s-${change.state}`}>{change.text}</td>
      {columns.map((c) => {
        if (c.kind === undefined) {
          return (
            <td key={c.id} class="cg">
              {usedBy(r)}
            </td>
          )
        }
        const cell = costCell(r, c.kind, t.open, t.inLoop)
        return (
          <td
            key={c.id}
            class={`cg cell s-${cell.state}${cell.strike ? ' strike' : ''}${cell.text === '•' ? ' below' : ''}`}
            aria-label={cell.label}
            title={cell.label}
          >
            {cell.text}
          </td>
        )
      })}
      <td class={`crisk${risk.risk ? ` rk-${risk.risk}` : ''}`} aria-label={risk.label} title={risk.label}>
        {risk.text}
      </td>
    </>
  )
}

// One row of the Calls treegrid. In the treegrid, a tr is a row and a td is a gridcell. The row is the focus stop.
// The inner buttons are for the mouse.
export function CallsRow(props: Props): JSX.Element {
  const { map, marks } = useServices()
  const { row: t, columns, wide, focused, selected, findings } = props
  return (
    <tr
      tabIndex={focused ? 0 : -1}
      data-key={t.key}
      aria-level={t.level + 1}
      aria-setsize={t.setsize}
      aria-posinset={t.posinset}
      aria-selected={selected}
      aria-expanded={t.expandable ? t.open : undefined}
    >
      {nameCell(t, wide, map)}
      {wide ? (
        costCells(t, columns, findings)
      ) : (
        <td class="ccost">{pillsOf(t, marks.on.value ? marks.kinds.value : new Set(), findings)}</td>
      )}
    </tr>
  )
}
