import type { JSX } from 'preact'
import { RISKS } from '../../codemap/marks'
import type { Finding } from '../../codemap/types'
import { useServices } from '../../workbench/registry'
import { waiting } from './MapBody'
import { RISK_ORDER, RiskPills } from './RiskPills'

// The Risks tab of the panel: the findings of the focus worktree, in groups by risk.
export function RisksBody(): JSX.Element {
  const { map, scan, store } = useServices()
  const worktree = store.focus.value?.worktree ?? ''
  const focus = scan.focus.value
  if (focus.state !== 'ready') return waiting(focus, () => map.reload(), 'Scanning the worktree.')
  const { result } = focus.value
  const all = scan.showAccepted.value
  const list = result.findings.filter((f) => all || !f.accepted)
  const go = (f: Finding) =>
    store.open({ kind: 'code', worktree, path: f.file, line: f.line }, { preview: true })
  const show = (f: Finding) => {
    void map.revealPath(f.path)
    map.setView('calls')
  }
  return (
    <div class="mbody risks">
      <div class="rkhead">
        <span class="rkpills">
          <RiskPills summary={result.summary} />
        </span>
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
        <button type="button" class="btn sm" onClick={() => scan.open(worktree)}>
          Open the scan
        </button>
      </div>
      {list.length === 0 ? (
        <p class="empty">No risky cost change. Each finding asks a question, and this scan has none.</p>
      ) : (
        RISK_ORDER.map((risk) => {
          const group = list.filter((f) => f.risk === risk)
          if (group.length === 0) return null
          const r = RISKS[risk]
          return (
            <section key={risk} class="rkgroup">
              <h4 class={`mh rk-${risk}`}>
                {r.glyph} {r.word} · {group.length}
              </h4>
              <ul class="rklist">
                {group.map((f) => (
                  <li key={f.id} class={f.accepted ? 'racc' : undefined}>
                    <div class="rkrule">
                      <span class={`rk-${risk}`}>{f.rule}</span>
                      <span class="cn">{f.name}</span>
                      {f.accepted && <span class="meta">accepted</span>}
                    </div>
                    <button type="button" class="lnk rkfile" onClick={() => go(f)}>
                      {f.file}:{f.line}
                    </button>
                    {f.entries.length > 0 && <div class="meta">from {f.entries.join(', ')}</div>}
                    <div class="rtext">{f.detail}</div>
                    {f.check && (
                      <div class="rtext">
                        <strong>Check:</strong> {f.check}
                      </div>
                    )}
                    <div class="rbtns">
                      <button type="button" class="btn sm" onClick={() => show(f)}>
                        Show in Calls
                      </button>
                      {f.risk !== 'gain' &&
                        (f.accepted ? (
                          <button
                            type="button"
                            class="btn sm"
                            onClick={() => void scan.reopen(worktree, [f.id])}
                          >
                            Reopen
                          </button>
                        ) : (
                          <button
                            type="button"
                            class="btn sm"
                            onClick={() => void scan.accept(worktree, [f.id])}
                          >
                            Accept
                          </button>
                        ))}
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          )
        })
      )}
    </div>
  )
}
