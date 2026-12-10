import type { JSX } from 'preact'
import { useEffect } from 'preact/hooks'
import type { Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { CleanRow } from './CleanRow'

// The clean-up plan: the worktrees that look done, what Arbor would run, and the button that removes them.
function CleanPlanEditor(_props: { target: Target }): JSX.Element {
  const { clean } = useServices()
  const plan = clean.plan.value
  useEffect(() => {
    if (clean.plan.peek().state === 'idle') void clean.loadPlan()
  }, [clean])
  if (plan.state === 'idle' || plan.state === 'loading')
    return <p class="empty mpad">Checking the worktrees.</p>
  if (plan.state === 'error')
    return (
      <div class="empty mpad" role="alert">
        {plan.error.message}{' '}
        <button type="button" class="btn sm" onClick={() => void clean.loadPlan()}>
          Try again
        </button>
      </div>
    )
  const items = plan.value.items
  const picked = clean.toRemove.value
  const n = picked.length
  const label = `${n} ${n === 1 ? 'worktree' : 'worktrees'}`
  const res = clean.result.value
  return (
    <div class="clean">
      <p class="clean-bar">Clean up · a dry run first; only git worktree remove and git branch -d</p>
      {items.length === 0 ? (
        <p class="empty">No linked worktrees to clean up.</p>
      ) : (
        <table class="ctable">
          <thead>
            <tr>
              <th scope="col">Select</th>
              <th scope="col">Worktree</th>
              <th scope="col">Branch</th>
              <th scope="col">Signal</th>
              <th scope="col">Last change</th>
            </tr>
          </thead>
          <tbody>
            {items.map((c) => (
              <CleanRow
                key={c.worktree.id}
                item={c}
                selected={clean.selection.value.has(c.worktree.id)}
                typed={clean.typed.value.get(c.worktree.id) ?? ''}
                onToggle={() => clean.toggle(c.worktree.id)}
                onType={(text) => clean.typeConfirm(c.worktree.id, text)}
              />
            ))}
          </tbody>
        </table>
      )}
      <h3 class="clean-h">Dry run · {label}</h3>
      <pre class="clean-pre">
        {clean.preview.value.length ? clean.preview.value.join('\n') : 'Nothing is selected.'}
      </pre>
      <div class="clean-act">
        <button
          type="button"
          class="btn pri"
          disabled={n === 0 || clean.busy.value}
          onClick={() => void clean.apply()}
        >
          Remove {label}
        </button>
        <button type="button" class="btn" onClick={() => void clean.loadPlan()}>
          Check again
        </button>
        <span class="xmsg" role="status">
          {clean.message.value}
          {res && ` Removed ${res.removed.length}.`}
          {res?.removed.some((r) => r.trash) &&
            ` Saved changes: ${res.removed
              .map((r) => r.trash)
              .filter(Boolean)
              .join(', ')}.`}
          {res?.removed.flatMap((r) => r.warnings).join(' ')}
        </span>
      </div>
    </div>
  )
}

export const cleanPlanKind: EditorKind = {
  id: 'clean-plan',
  title: 'Clean up',
  canOpen: (t) => t.kind === 'clean',
  component: CleanPlanEditor,
}
