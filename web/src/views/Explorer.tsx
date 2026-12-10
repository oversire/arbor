import type { JSX } from 'preact'
import type { Scope } from '../state/store'
import { useServices } from '../workbench/registry'
import { VirtualList } from '../workbench/VirtualList'
import { ExplorerRow } from './ExplorerRow'
import { moveKey, type Row } from './explorerModel'

const ROW_HEIGHT = 26
const NAV_KEYS = new Set(['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'Home', 'End', 'Enter', ' '])
const SCOPES: { id: Scope; label: string }[] = [
  { id: 'folder', label: 'Folder' },
  { id: 'worktrees', label: 'Worktrees' },
  { id: 'branches', label: 'Branches' },
]

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? '' : 's'}`
}

export function Explorer(): JSX.Element {
  const { store, explorer } = useServices()
  const rows = explorer.rows.value
  const snap = explorer.snapshot.value
  const scope = store.scope.value
  const target = store.activeTab.value?.target
  const at = rows.findIndex((r) => r.node.key === explorer.focused.value)

  const onKey = (e: KeyboardEvent, index: number) => {
    if (!NAV_KEYS.has(e.key) || e.ctrlKey || e.metaKey || e.altKey || rows.length === 0) return
    e.preventDefault()
    const move = moveKey(rows, Math.max(index, 0), e.key)
    const row = rows[move.index]
    if (!row) return
    explorer.focused.value = row.node.key
    if (move.action === 'expand' || move.action === 'collapse') void explorer.toggle(row.node.key)
    else if (move.action) void explorer.activate(row.node, move.action === 'preview')
  }

  const renderRow = (row: Row, _i: number, id: string) => (
    <ExplorerRow row={row} id={id} selected={explorer.isSelected(row.node, target)} model={explorer} />
  )

  const info =
    snap.state === 'ready'
      ? `${plural(snap.value.repos.length, 'repo')} · ${plural(snap.value.worktrees.length, 'worktree')}`
      : snap.state === 'error'
        ? 'Could not load'
        : 'Loading…'
  return (
    <div class="explorer">
      <div class="sbh">
        <div class="seg" role="radiogroup" aria-label="Explorer scope">
          {SCOPES.map((s) => (
            <label key={s.id} class={scope === s.id ? 'on' : ''}>
              <input
                type="radio"
                name="explorer-scope"
                value={s.id}
                checked={scope === s.id}
                onChange={() => store.setScope(s.id)}
              />
              {s.label}
            </label>
          ))}
        </div>
        <div class="meta2">
          <span>{info}</span>
          <label>
            <input
              type="checkbox"
              checked={store.changedOnly.value}
              onChange={(e) => {
                store.changedOnly.value = e.currentTarget.checked
              }}
            />{' '}
            Changed only
          </label>
        </div>
      </div>
      {explorer.error.value && (
        <p class="err" role="alert">
          {explorer.error.value}
        </p>
      )}
      <VirtualList
        items={rows}
        rowHeight={ROW_HEIGHT}
        label="Files"
        active={at}
        onKey={onKey}
        render={renderRow}
      />
      {rows.length === 0 && snap.state === 'ready' && <p class="empty">No files.</p>}
    </div>
  )
}
