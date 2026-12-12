import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { useServices } from '../../workbench/registry'
import { CallsRow } from './CallsRow'
import { columnsOf, firstHeader, treeKeyAction } from './outlineTree'

// The Calls treegrid: one row for each visible call, with the cost columns (wide) or a COST cell (narrow).
export function CallsTable(props: { wide: boolean }): JSX.Element {
  const { map, marks, store, explorer, scan } = useServices()
  const { wide } = props
  const rows = map.calls.value
  const selected = map.selected.value
  const [focusKey, setFocusKey] = useState<string | undefined>(undefined)
  const table = useRef<HTMLTableElement>(null)
  const moved = useRef(false)
  const has = (k: string | undefined) => k !== undefined && rows.some((t) => t.key === k)
  const focused = has(focusKey) ? focusKey : has(selected) ? selected : rows[0]?.key

  useEffect(() => {
    if (!moved.current || focused === undefined) return
    moved.current = false
    const tr = [...(table.current?.querySelectorAll<HTMLElement>('tr[data-key]') ?? [])].find(
      (el) => el.dataset.key === focused,
    )
    tr?.focus()
  }, [focused])

  if (rows.length === 0) return <p class="empty">No indexed function here.</p>
  const kinds = marks.on.value ? marks.kinds.value : new Set<string>()
  const all = rows.map((t) => t.row)
  const columns = wide ? columnsOf(all, kinds) : []
  const byRow = scan.byRow.value
  const head = firstHeader(all)
  const model = head === 'MODEL'

  const onKeyDown = (e: KeyboardEvent) => {
    const a = treeKeyAction(e, rows, focused ?? '')
    if (!a) return
    e.preventDefault()
    const t = rows.find((r) => r.key === a.key)
    if (!t) return
    switch (a.kind) {
      case 'focus':
        moved.current = true
        setFocusKey(a.key)
        map.selectRow(a.key, false)
        break
      case 'open':
        if (t.loaded) map.toggleRow(a.key, false)
        else void map.expandRow(a.key, t.row)
        break
      case 'close':
        map.toggleRow(a.key, true)
        break
      case 'select':
        map.selectRow(a.key, true)
        break
      case 'go':
        map.gotoRow(t.row, a.key)
        break
    }
  }
  const onFocusIn = (e: FocusEvent) => {
    const key = (e.target as HTMLElement).closest<HTMLElement>('tr[data-key]')?.dataset.key
    if (key !== undefined && key !== focusKey) setFocusKey(key)
  }
  const wt = explorer.worktree(store.focus.value?.worktree ?? '')
  const base = !wt || wt.main ? 'the base' : (wt.status?.base.ref ?? 'the base')

  return (
    <>
      <table
        ref={table}
        class={wide ? 'ctab' : 'ctab narrow'}
        // biome-ignore lint/a11y/noNoninteractiveElementToInteractiveRole: a treegrid is a table with rows that open and close (WAI-ARIA treegrid)
        role="treegrid"
        aria-label="Calls"
        onKeyDown={onKeyDown}
        onFocusIn={onFocusIn}
      >
        <thead>
          <tr>
            <th scope="col">{head}</th>
            {wide ? (
              <>
                <th scope="col">CHANGE</th>
                {columns.map((c) => (
                  <th key={c.id} scope="col">
                    {c.label}
                  </th>
                ))}
                <th scope="col" class="crisk">
                  RISK
                </th>
              </>
            ) : (
              <th scope="col">COST</th>
            )}
          </tr>
        </thead>
        <tbody>
          {rows.map((t) => (
            <CallsRow
              key={t.key}
              row={t}
              columns={columns}
              wide={wide}
              focused={t.key === focused}
              selected={t.key === selected}
              findings={byRow.get(t.row.id)}
            />
          ))}
        </tbody>
      </table>
      {wide && (
        <p class="clegend">
          A number is the count in the function itself. (n) after a name is the number of calls under a closed
          row. • means that a cost of that kind is under it. ↻ means that the caller calls it in a loop. The
          sign and the color show the change against {base}: <span class="cell s-new">+ new</span>,{' '}
          <span class="cell s-changed">~ changed</span>, <span class="cell s-removed strike">− removed</span>.
          RISK shows the scan findings of the call itself: ▲ High, ◆ Medium, ● Low, ○ Gain.
          {model &&
            ' A model calls the models that it reads with ref() and source(). USED BY counts the models and exposures that read it.'}
        </p>
      )}
    </>
  )
}
