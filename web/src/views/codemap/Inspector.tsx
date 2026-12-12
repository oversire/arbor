import type { JSX } from 'preact'
import { markLabel, signOf } from '../../codemap/marks'
import { qualifierOf, shortId } from '../../codemap/symbols'
import type { EntryPath, OutlineRow } from '../../codemap/types'
import type { Loadable } from '../../state/store'
import { useServices } from '../../workbench/registry'

const KIND_NAMES: Record<string, string> = { model: 'Model', source: 'Source', exposure: 'Exposure' }

function kindLine(r: OutlineRow): string {
  return r.entry ? `Entry point · ${r.entry}` : (KIND_NAMES[r.kind] ?? 'Function')
}

function changeText(r: OutlineRow, branch: string, base: string): { text: string; cls: string } {
  const on = branch ? ` on ${branch}` : ''
  switch (r.change?.kind) {
    case 'added':
      return { text: `+ new${on}`, cls: 's-new' }
    case 'modified':
      return { text: `~ changed${on}`, cls: 's-changed' }
    case 'removed':
      return { text: `− removed${on}`, cls: 's-removed' }
  }
  return { text: `same as ${base}`, cls: 's-same' }
}

function pathText(p: EntryPath): string {
  const [first = '', ...rest] = p.ids
  return [p.entry ?? shortId(first), ...rest.map(shortId)].join(' > ')
}

// The own marks of the row, each with a button that opens the file at its line.
function marksList(r: OutlineRow, model: boolean, go: (line: number) => void): JSX.Element {
  const marks = r.marks ?? []
  if (marks.length === 0) {
    return <p class="empty">{model ? 'No cost marks in this model.' : 'No cost marks in this function.'}</p>
  }
  return (
    <ul class="imarks">
      {marks.map((m) => (
        <li key={`${m.kind}|${m.value}|${m.line}|${m.state}`}>
          <span class={`ik cell s-${m.state}`}>
            {signOf(m.state)}
            {markLabel(m.kind)}
          </span>
          <span class={m.state === 'removed' ? 'iv strike' : 'iv'}>
            {m.value}
            {m.detail ? ` · ${m.detail}` : ''}
          </span>
          <button
            type="button"
            class="lnk il"
            aria-label={`Open ${r.file} at line ${m.line}`}
            onClick={() => go(m.line)}
          >
            L{m.line}
          </button>
        </li>
      ))}
    </ul>
  )
}

// The entry paths above the row.
function reachedList(reached: Loadable<readonly EntryPath[]>): JSX.Element {
  if (reached.state === 'error') {
    return (
      <p class="err" role="alert">
        {reached.error.message}
      </p>
    )
  }
  if (reached.state !== 'ready') {
    return (
      <p class="empty" role="status">
        Loading.
      </p>
    )
  }
  if (reached.value.length === 0) return <p class="empty">No entry point above it.</p>
  return (
    <ul class="ipaths">
      {reached.value.map((p) => (
        <li key={p.ids.join('>')} class="imono">
          {pathText(p)}
        </li>
      ))}
    </ul>
  )
}

// The inspector of the Calls tab: the selected call, its own cost, the kinds under it and the entry points above it.
export function Inspector(): JSX.Element {
  const { map, notes, store, explorer } = useServices()
  const t = map.selectedRow.value
  if (!t) {
    return (
      <aside class="insp" aria-label="Selected call">
        <p class="empty">Select a call to see its cost.</p>
      </aside>
    )
  }
  const r = t.row
  const model = r.kind === 'model'
  const worktree = store.focus.value?.worktree ?? ''
  const wt = explorer.worktree(worktree)
  const base = !wt || wt.main ? 'the base' : (wt.status?.base.ref ?? 'the base')
  const change = changeText(r, wt && !wt.main ? wt.branch : '', base)
  const under = (r.below ?? []).map((b) => `${signOf(b.state)}${markLabel(b.kind)} ${b.count}`).join(' · ')
  const go = (line: number) => map.gotoRow({ file: r.file, line }, t.key)
  return (
    <aside class="insp" aria-label="Selected call">
      <div>
        <div class="ikind">{kindLine(r)}</div>
        <div class="ifull">
          {qualifierOf(r.id, r.name)}
          {r.name}
        </div>
        <button type="button" class="lnk ifile" onClick={() => go(r.line)}>
          {r.file}:{r.line}
        </button>
        <span class={`ichg cell ${change.cls}`}>{change.text}</span>
      </div>
      <section>
        <h4 class="ih">{model ? 'COST IN THIS MODEL' : 'COST IN THIS FUNCTION'}</h4>
        {marksList(r, model, go)}
      </section>
      <section>
        <h4 class="ih">UNDER IT</h4>
        <div class="imono">{under || 'Nothing'}</div>
      </section>
      {model && (
        <section>
          <h4 class="ih">USED BY</h4>
          <div class="imono">{r.callers ?? 0}</div>
        </section>
      )}
      <section>
        <h4 class="ih">REACHED FROM</h4>
        {reachedList(map.reachedFrom.value)}
      </section>
      <div class="ibtns">
        <button type="button" class="btn pri" onClick={() => go(r.line)}>
          {model ? 'Open model' : 'Open at line'}
        </button>
        <button type="button" class="btn" onClick={() => map.showTree(r.id)}>
          Show only this tree
        </button>
        <button
          type="button"
          class="btn"
          disabled={!worktree}
          onClick={() => notes.composeAt(worktree, { path: r.file, line: r.line })}
        >
          Add review note
        </button>
        {model && (
          <button
            type="button"
            class="btn"
            onClick={() => {
              map.zoomTo(r.section)
              map.openTab('flow')
            }}
          >
            Show in Flows
          </button>
        )}
      </div>
    </aside>
  )
}
