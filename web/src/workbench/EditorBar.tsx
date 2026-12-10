import type { JSX } from 'preact'
import { DEFAULT_DIFF, type DiffSpec } from '../state/store'
import { Breadcrumb } from './Breadcrumb'
import { useServices } from './registry'

const MODES: [DiffSpec['mode'], string][] = [
  ['all', 'All changes'],
  ['commits', 'Commits only'],
  ['uncommitted', 'Uncommitted'],
]

// The path of the file, and the switches of the editor: Code or Diff, the layout and what to compare.
export function EditorBar(): JSX.Element | null {
  const { store, registry } = useServices()
  const tab = store.activeTab.value
  if (!tab) return null
  const { target } = tab
  const diff = target.kind === 'diff'
  const spec = { ...DEFAULT_DIFF, ...target.diff }
  const run = (id: string) =>
    void registry
      .commands()
      .find((c) => c.id === id)
      ?.run(store)
  const pick = (on: boolean, label: string, onClick: () => void, title?: string) => (
    <button type="button" aria-pressed={on} title={title} onClick={onClick}>
      {label}
    </button>
  )
  return (
    <div class="xbar">
      <Breadcrumb />
      <div class="xtools">
        <fieldset class="tseg">
          <legend class="vh">View</legend>
          {pick(!diff, 'Code', () => {
            if (diff) run('code.open')
          })}
          {pick(diff, 'Diff', () => {
            if (!diff) run('diff.open')
          })}
        </fieldset>
        {diff && (
          <>
            <fieldset class="tseg">
              <legend class="vh">Diff layout</legend>
              {pick(spec.layout === 'unified', 'Unified', () => store.setDiff({ layout: 'unified' }))}
              {pick(spec.layout === 'split', 'Split', () => store.setDiff({ layout: 'split' }))}
            </fieldset>
            <select
              class="tsel"
              aria-label="What to compare"
              value={spec.mode}
              onChange={(e) => store.setDiff({ mode: e.currentTarget.value as DiffSpec['mode'] })}
            >
              {MODES.map(([id, label]) => (
                <option key={id} value={id}>
                  {label}
                </option>
              ))}
            </select>
          </>
        )}
        {target.ref ? (
          <span class="meta">read-only</span>
        ) : (
          <button type="button" class="tbtn" disabled title="The edit mode is not on yet.">
            Edit
          </button>
        )}
      </div>
    </div>
  )
}
