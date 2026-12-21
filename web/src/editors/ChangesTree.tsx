import type { JSX } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import type { ChangesRepo } from '../api/types'
import type { ChangeFile, ChangeRow, ChangesModel } from '../state/changes'
import { useServices } from '../workbench/registry'
import { VirtualList } from '../workbench/VirtualList'

const ROW_HEIGHT = 26

type KeyState = {
  rows: ChangeRow[]
  index: number
  setActive(index: number): void
  setCollapsed(id: string, collapsed: boolean): void
  select(file: ChangeFile): void
  open(file: ChangeFile): void
}

function letterOf(status: string): string {
  switch (status) {
    case 'added':
      return 'A'
    case 'modified':
      return 'M'
    case 'deleted':
      return 'D'
    case 'renamed':
      return 'R'
    case 'copied':
      return 'C'
    case 'type_changed':
      return 'T'
    case 'untracked':
      return '?'
    default:
      return '?'
  }
}

function counts(files: number, additions: number, deletions: number): string {
  return `${files} files +${additions} −${deletions}`
}

function repoText(repo: ChangesRepo): string {
  const parts = [repo.detached ? '(detached)' : repo.branch, `base ${repo.base.ref}`]
  if (repo.ahead !== 0) parts.push(`${repo.ahead} ahead`)
  if (repo.behind !== 0) parts.push(`${repo.behind} behind`)
  if (repo.dirty) parts.push('dirty')
  return parts.join(' · ')
}

function rowIcon(row: ChangeRow): JSX.Element | null {
  if (row.kind === 'file' && row.file) {
    const letter = letterOf(row.file.file.status)
    return <span class={`sl st-${letter}`}>{letter}</span>
  }
  if (row.kind === 'file') return null
  return (
    <span class="chev" aria-hidden="true">
      {row.open ? '▾' : '▸'}
    </span>
  )
}

function rowDetails(row: ChangeRow, repo: ChangesRepo | undefined): JSX.Element {
  const summary =
    row.kind === 'file' && row.file
      ? `+${row.file.file.additions} −${row.file.file.deletions}`
      : counts(row.files, row.additions, row.deletions)
  return (
    <>
      <span class="meta">{summary}</span>
      {repo && <span class="meta">{repoText(repo)}</span>}
      {row.note && <span class="meta chg-note">{row.note}</span>}
      {row.error && <span class="chg-error">{row.error}</span>}
    </>
  )
}

function moveDown(s: KeyState): void {
  s.setActive(Math.min(s.index + 1, s.rows.length - 1))
}

function moveUp(s: KeyState): void {
  s.setActive(Math.max(s.index - 1, 0))
}

function moveRight(s: KeyState, row: ChangeRow): void {
  if (row.kind === 'file') return
  if (!row.open) {
    s.setCollapsed(row.id, false)
    return
  }
  const next = s.rows[s.index + 1]
  if (next && next.depth > row.depth) s.setActive(s.index + 1)
}

function moveLeft(s: KeyState, row: ChangeRow): void {
  if (row.kind !== 'file' && row.open) {
    s.setCollapsed(row.id, true)
    return
  }
  let j = s.index - 1
  while (j >= 0 && (s.rows[j]?.depth ?? 0) >= row.depth) j--
  if (j >= 0) s.setActive(j)
}

function activateRow(s: KeyState, row: ChangeRow): void {
  if (row.kind !== 'file' || !row.file) return
  s.select(row.file)
  s.open(row.file)
}

function previewRow(s: KeyState, row: ChangeRow): void {
  if (row.kind !== 'file' || !row.file) return
  s.select(row.file)
}

function handleRowKey(e: KeyboardEvent, state: KeyState): void {
  if (state.rows.length === 0) return
  const i = Math.max(0, Math.min(state.index, state.rows.length - 1))
  const row = state.rows[i]
  if (!row) return
  const s = { ...state, index: i }
  switch (e.key) {
    case 'ArrowDown':
      e.preventDefault()
      moveDown(s)
      break
    case 'ArrowUp':
      e.preventDefault()
      moveUp(s)
      break
    case 'Home':
      e.preventDefault()
      s.setActive(0)
      break
    case 'End':
      e.preventDefault()
      s.setActive(state.rows.length - 1)
      break
    case 'ArrowRight':
      if (row.kind === 'file') return
      e.preventDefault()
      moveRight(s, row)
      break
    case 'ArrowLeft':
      e.preventDefault()
      moveLeft(s, row)
      break
    case 'Enter':
      e.preventDefault()
      activateRow(s, row)
      break
    case ' ':
      e.preventDefault()
      previewRow(s, row)
      break
  }
}

function rowKeyDown(e: KeyboardEvent, row: ChangeRow, choose: (row: ChangeRow) => void): void {
  if (e.key !== 'Enter' && e.key !== ' ') return
  e.preventDefault()
  e.stopPropagation()
  choose(row)
}

// The tree of parts, repos, folders and files of the changes page.
export function ChangesTree(props: { model: ChangesModel; selected?: string }): JSX.Element {
  const { model, selected } = props
  const { store } = useServices()
  const rows = model.rows.value
  const state = model.result.value
  const result = state.state === 'ready' ? state.value : undefined
  const [active, setActive] = useState(0)

  useEffect(() => {
    if (active >= rows.length) setActive(Math.max(rows.length - 1, 0))
  }, [active, rows.length])

  const repoRows = new Map<string, ChangesRepo>()
  if (result) {
    for (const part of result.parts) {
      for (const repo of part.repos) {
        repoRows.set(`repo/${part.id}/${repo.worktree}`, repo)
        if (!repoRows.has(`repo/${repo.name}`)) repoRows.set(`repo/${repo.name}`, repo)
      }
    }
  }

  const setCollapsed = (id: string, collapsed: boolean) => {
    const next = new Set(model.collapsed.peek())
    if (collapsed) next.add(id)
    else next.delete(id)
    model.collapsed.value = next
  }

  const openFile = (f: ChangeFile) => {
    const layout = store.activeTab.peek()?.target.diff?.layout ?? 'unified'
    store.open({
      kind: 'diff',
      worktree: f.worktree,
      path: f.file.path,
      diff: { mode: 'all', base: f.base, layout },
    })
  }

  const choose = (row: ChangeRow) => {
    if (row.kind === 'file' && row.file) model.select(row.file)
    else if (row.kind !== 'file') setCollapsed(row.id, row.open)
  }

  const select = (file: ChangeFile) => model.select(file)
  const open = (file: ChangeFile) => {
    model.select(file)
    openFile(file)
  }

  const render = (row: ChangeRow, i: number, id: string): JSX.Element => {
    const isSel = row.id === selected || row.file?.sub === selected
    const cls = ['trow', 'chg-row', row.kind]
    if (isSel) cls.push('sel')
    if (i === active) cls.push('cur')
    const repo = row.kind === 'repo' ? repoRows.get(row.id) : undefined
    return (
      <div
        id={id}
        role="treeitem"
        aria-level={row.depth + 1}
        aria-expanded={row.kind === 'file' ? undefined : row.open}
        aria-selected={isSel}
        tabIndex={-1}
        class={cls.join(' ')}
        style={{ paddingLeft: `${8 + row.depth * 14}px` }}
        onClick={() => {
          setActive(i)
          choose(row)
        }}
        onKeyDown={(e) => rowKeyDown(e, row, choose)}
      >
        {rowIcon(row)}
        <span class={row.kind === 'part' ? 'nm mono' : 'nm'}>{row.name}</span>
        {rowDetails(row, repo)}
      </div>
    )
  }

  return (
    <VirtualList
      items={rows}
      rowHeight={ROW_HEIGHT}
      label="Changed files"
      active={active}
      onKey={(e, index) => handleRowKey(e, { rows, index, setActive, setCollapsed, select, open })}
      render={render}
    />
  )
}
