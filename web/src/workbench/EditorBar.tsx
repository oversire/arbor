import type { JSX } from 'preact'
import type { EditSession } from '../state/edit'
import { DEFAULT_DIFF, type DiffSpec, isFileTarget, type Tab } from '../state/store'
import { Breadcrumb } from './Breadcrumb'
import { useServices } from './registry'

const MODES: [DiffSpec['mode'], string][] = [
  ['all', 'All changes'],
  ['commits', 'Commits only'],
  ['uncommitted', 'Uncommitted'],
]

// The text that tells the state of the edit.
function editText(s: EditSession): string {
  if (s.status === 'saving') return 'Saving.'
  if (s.status === 'error') return s.message ?? ''
  if (s.diskChanged) return 'The file changed on disk. Save shows both versions.'
  return s.dirty ? 'Not saved.' : (s.message ?? '')
}

// Save and Cancel, and the state of the edit.
function EditingTools(props: { session: EditSession; run(id: string): void }): JSX.Element {
  const { session: s, run } = props
  const busy = s.status === 'saving' || s.status === 'conflict' || (!s.dirty && !s.diskChanged)
  return (
    <>
      <span class="xmsg" role="status">
        {editText(s)}
      </span>
      <button
        type="button"
        class="btn sm pri"
        disabled={busy}
        title="Save (Mod+S)"
        onClick={() => run('file.save')}
      >
        Save
      </button>
      <button type="button" class="btn sm" title="Cancel (Escape)" onClick={() => run('file.cancel')}>
        Cancel
      </button>
    </>
  )
}

// Edit, or Save and Cancel while the file is in edit mode, or why the file is read-only.
function EditTools(props: { tab: Tab; run(id: string): void }): JSX.Element {
  const { edit } = useServices()
  const { tab, run } = props
  const session = edit.edits.value.get(tab.id)
  const can = edit.canEdit(tab)
  if (tab.target.kind === 'diff')
    return (
      <button type="button" class="tbtn" disabled title="Switch to Code to edit">
        Edit
      </button>
    )
  if (session) return <EditingTools session={session} run={run} />
  if (!can.ok) return <span class="meta">{can.reason}</span>
  return (
    <button type="button" class="tbtn" onClick={() => run('file.edit')}>
      Edit
    </button>
  )
}

// The path of the file, and the switches of the editor: Code or Diff, the layout and what to compare.
export function EditorBar(): JSX.Element | null {
  const { store, registry } = useServices()
  const tab = store.activeTab.value
  if (!tab) return null
  const { target } = tab
  if (!isFileTarget(target))
    return (
      <div class="xbar">
        <span class="crumb">{registry.editorFor(target)?.title ?? tab.title}</span>
      </div>
    )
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
        <EditTools tab={tab} run={run} />
      </div>
    </div>
  )
}
