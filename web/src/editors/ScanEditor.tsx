import type { JSX } from 'preact'
import { useState } from 'preact/hooks'
import { findingNote, markLabel, RISKS } from '../codemap/marks'
import { ROOT_ID } from '../codemap/sections'
import type { Finding, IndexerInfo, MarkCount } from '../codemap/types'
import type { Target } from '../state/store'
import { waiting } from '../views/codemap/MapBody'
import { RiskPills } from '../views/codemap/RiskPills'
import type { ScanView } from '../views/codemap/scanModel'
import { type EditorKind, type Services, useServices } from '../workbench/registry'

const LANG_NAMES: Record<string, string> = {
  go: 'Go',
  js: 'JavaScript',
  ts: 'TypeScript',
  py: 'Python',
  sql: 'SQL',
  dbt: 'dbt',
  html: 'HTML',
}

// The rule text of RulesVersion 1.
const RULES_VERSION = 1
const RULE_TEXT: readonly { risk: Finding['risk']; text: string }[] = [
  {
    risk: 'high',
    text: 'New SQL, OUT, FILE or EXE in a loop, also through a call (N+1). A new go in a loop with no limit. A cross join. An incremental model with no incremental filter.',
  },
  {
    risk: 'medium',
    text: 'New I/O or a wait in the path of an HTTP route. A changed SQL text. A client with no timeout. A changed materialization. A new join or a new full scan. A sort in a view that 3 or more models read.',
  },
  {
    risk: 'low',
    text: 'New CPU work in a loop. A Jinja loop. SELECT * in a model that other models read.',
  },
  { risk: 'gain', text: 'A cost that the change removes.' },
]

function langText(ix: IndexerInfo): string {
  const name = LANG_NAMES[ix.lang] ?? ix.lang
  return ix.dialect ? `${name} (${ix.dialect})` : name
}

function short(commit: string): string {
  return commit.slice(0, 7)
}

function changeText(k: MarkCount): string {
  const parts: string[] = []
  if (k.new > 0) parts.push(`+${k.new} new`)
  if (k.changed > 0) parts.push(`~${k.changed} changed`)
  if (k.removed > 0) parts.push(`−${k.removed} removed`)
  return parts.length > 0 ? parts.join(' · ') : 'same'
}

// The color follows the first part of the change text.
function changeState(k: MarkCount): string {
  if (k.new > 0) return 'new'
  if (k.changed > 0) return 'changed'
  return k.removed > 0 ? 'removed' : 'same'
}

function entriesText(f: Finding): string {
  const more = f.entry_count - f.entries.length
  return `from ${f.entries.join(', ')}${more > 0 ? ` (+${more} more)` : ''}`
}

// The side tables: the cost against the baseline and the rule text.
function sideTables(v: ScanView): JSX.Element {
  const { result } = v
  const kinds = result.kinds.filter((k) => k.count > 0 || k.removed > 0)
  return (
    <div class="scside">
      <h2>Cost against the baseline</h2>
      <table class="sct sccost">
        <thead>
          <tr>
            <th scope="col">KIND</th>
            <th scope="col" class="num">
              {result.base.ref || 'base'}
            </th>
            <th scope="col" class="num">
              {result.head.ref || 'head'}
            </th>
            <th scope="col">CHANGE</th>
          </tr>
        </thead>
        <tbody>
          {kinds.map((k) => (
            <tr key={k.kind}>
              <th scope="row" class="sckind">
                {markLabel(k.kind)}
              </th>
              <td class="num">{k.count - k.new + k.removed}</td>
              <td class="num">{k.count}</td>
              <td class={`cell s-${changeState(k)}`}>{changeText(k)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {kinds.length === 0 && <p class="empty">No cost marks.</p>}
      <h2>How the risk is set</h2>
      <table class="sct">
        <thead>
          <tr>
            <th scope="col">RISK</th>
            <th scope="col">RULE</th>
          </tr>
        </thead>
        <tbody>
          {RULE_TEXT.map((r) => (
            <tr key={r.risk}>
              <td class={`rk-${r.risk} scnw`}>
                {RISKS[r.risk].glyph} {RISKS[r.risk].word}
              </td>
              <td>{r.text}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p class="scnote">
        A match by name only, or an index on the filter column, makes the risk one step lower.
      </p>
      <p class="scnote">
        Arbor does not know table sizes or traffic. So each finding asks a question, and the reviewer or the
        agent answers it.
      </p>
    </div>
  )
}

type RowProps = {
  f: Finding
  picked: boolean
  pick: (on: boolean) => void
  go: () => void
  reopen: () => void
}

function findingRow(p: RowProps): JSX.Element {
  const { f } = p
  const r = RISKS[f.risk]
  return (
    <tr key={f.id} class={f.accepted ? 'racc' : undefined}>
      <td>
        <input
          type="checkbox"
          checked={p.picked}
          aria-label={`Select ${f.rule} at ${f.file}:${f.line}`}
          onChange={(e) => p.pick(e.currentTarget.checked)}
        />
      </td>
      <td>
        <div class={`rk-${f.risk} scnw`}>
          {r.glyph} {r.word}
        </div>
        <div class="scrule">{f.rule}</div>
        {f.accepted && (
          <button type="button" class="btn sm" onClick={p.reopen}>
            Reopen
          </button>
        )}
      </td>
      <td>
        <div class="scname">{f.name}</div>
        <button type="button" class="lnk scfile" onClick={p.go}>
          {f.file}:{f.line}
        </button>
        {f.entries.length > 0 && <div class="meta">{entriesText(f)}</div>}
      </td>
      <td>{f.detail}</td>
      <td>{f.check}</td>
    </tr>
  )
}

// Shows the calls of a finding. The map must show the worktree of the scan first.
function showInCalls(sv: Services, worktree: string, f: Finding): void {
  if (sv.store.focus.peek()?.worktree !== worktree) sv.store.pinMap({ worktree, section: ROOT_ID })
  void sv.map.revealPath(f.path)
  sv.map.openTab('map')
}

// The Scan tab: the full report of one worktree, the cost against the baseline and the rule text.
function ScanEditor(props: { target: Target }): JSX.Element {
  const sv = useServices()
  const { scan, map, notes, store, explorer } = sv
  const worktree = props.target.worktree
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set())
  const [note, setNote] = useState('')
  const report = scan.reportFor(worktree)
  if (report.state !== 'ready') {
    return <div class="scan">{waiting(report, () => map.reload(), 'Scanning the worktree.')}</div>
  }
  const v = report.value
  const { result } = v
  const all = scan.showAccepted.value
  const list = result.findings.filter((f) => all || !f.accepted)
  const chosen = list.filter((f) => picked.has(f.id))
  const acceptable = chosen.filter((f) => f.risk !== 'gain' && !f.accepted)
  const name = explorer.worktree(worktree)?.name ?? worktree
  const head = `${result.head.ref || short(result.head.commit)}${result.head.dirty ? ' + files not committed' : ''}`
  const langs = result.versions.indexers.map(langText).join(', ')
  const go = (f: Finding) =>
    store.open({ kind: 'code', worktree, path: f.file, line: f.line }, { preview: true })
  const pick = (id: string, on: boolean) => {
    const next = new Set(picked)
    if (on) next.add(id)
    else next.delete(id)
    setPicked(next)
  }
  const copy = async () => {
    const text = await scan.markdown(worktree)
    if (!text) return
    try {
      await navigator.clipboard.writeText(text)
      store.message.value = 'Copied the scan as Markdown.'
    } catch {
      store.message.value = 'Copy is blocked here.'
    }
  }
  const addNotes = async () => {
    const items = list
      .filter((f) => f.risk !== 'gain')
      .map((f) => ({
        path: f.file,
        line: f.line,
        symbol: f.symbol,
        kind: f.risk === 'low' ? ('nit' as const) : ('question' as const),
        text: findingNote(f),
      }))
    const n = await notes.addSymbolNotes(worktree, items)
    if (n > 0) store.message.value = n === 1 ? 'Added 1 review note.' : `Added ${n} review notes.`
  }
  const accept = async () => {
    const ok = await scan.accept(
      worktree,
      acceptable.map((f) => f.id),
      note.trim() || undefined,
    )
    if (ok) {
      setPicked(new Set())
      setNote('')
    }
  }
  const vers = [
    ...result.versions.indexers.map((i) => `${i.lang} ${i.version}`),
    `rules ${result.versions.rules}`,
  ]
  return (
    <div class="scan">
      <div class="schead">
        <h1>
          {list.length === 1 ? '1 finding' : `${list.length} findings`} on {name}
        </h1>
        <RiskPills summary={result.summary} />
        <span class="scline">
          Baseline{' '}
          <strong class="cmono">
            {result.base.ref || 'base'} @ {short(result.base.commit)}
          </strong>{' '}
          · head: {head}
          {langs ? ` · ${langs}` : ''} · {(v.tookMs / 1000).toFixed(1)} s
        </span>
        <span class="scbtns">
          <button type="button" class="btn" onClick={() => map.reload()}>
            Scan again
          </button>
          <button type="button" class="btn" onClick={() => void copy()}>
            Copy for a PR
          </button>
        </span>
      </div>
      <div class="scbody">
        <div class="scmain">
          <div class="scsub">
            <h2>Findings</h2>
            <label class="cchk">
              <input
                type="checkbox"
                checked={all}
                onChange={(e) => {
                  scan.showAccepted.value = e.currentTarget.checked
                }}
              />
              Show accepted ({result.summary.accepted})
            </label>
          </div>
          {list.length === 0 ? (
            <p class="empty">No risky cost change. Each finding asks a question, and this scan has none.</p>
          ) : (
            <div class="scwrap">
              <table class="sct scfind">
                <thead>
                  <tr>
                    <th scope="col" class="scchk">
                      <span class="vh">Select</span>
                    </th>
                    <th scope="col">RISK</th>
                    <th scope="col">WHERE</th>
                    <th scope="col">WHAT CHANGED</th>
                    <th scope="col">CHECK</th>
                  </tr>
                </thead>
                <tbody>
                  {list.map((f) =>
                    findingRow({
                      f,
                      picked: picked.has(f.id),
                      pick: (on) => pick(f.id, on),
                      go: () => go(f),
                      reopen: () => void scan.reopen(worktree, [f.id]),
                    }),
                  )}
                </tbody>
              </table>
            </div>
          )}
          <div class="scacts">
            <button
              type="button"
              class="btn pri"
              disabled={chosen.length === 0}
              onClick={() => {
                const f = chosen[0]
                if (f) showInCalls(sv, worktree, f)
              }}
            >
              Show in Calls
            </button>
            <button
              type="button"
              class="btn"
              disabled={!list.some((f) => f.risk !== 'gain')}
              onClick={() => void addNotes()}
            >
              Add all as review notes
            </button>
            <input
              type="text"
              class="scnotein"
              placeholder="Note (optional)"
              aria-label="Note (optional)"
              value={note}
              onInput={(e) => setNote(e.currentTarget.value)}
            />
            <button
              type="button"
              class="btn"
              disabled={acceptable.length === 0}
              onClick={() => void accept()}
            >
              Accept selected
            </button>
            <span class="scnote">An accepted finding does not show again until its code changes.</span>
          </div>
        </div>
        {sideTables(v)}
      </div>
      <p class="scfoot">
        {vers.join(' · ')}
        {result.versions.rules !== RULES_VERSION && ` · The rule text above is for rules ${RULES_VERSION}.`}
      </p>
    </div>
  )
}

export const scanKind: EditorKind = {
  id: 'scan',
  title: 'Scan',
  canOpen: (t) => t.kind === 'scan',
  component: ScanEditor,
  label: (t, sv) => sv.scan.title(t.worktree),
}
