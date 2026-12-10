import type { JSX } from 'preact'
import { useServices } from '../workbench/registry'

// The side view of the clean-up: the counts of the last plan and the button that opens the plan.
export function CleanView(): JSX.Element {
  const { clean } = useServices()
  const items = clean.items()
  const safe = items.filter((c) => c.selected).length
  const risky = items.filter((c) => !c.blocked && !c.selected).length
  const blocked = items.filter((c) => c.blocked).length
  return (
    <div class="cleanv">
      <p>
        Arbor lists the worktrees that look done: merged, with no commits, or with a folder that is gone. It
        never removes a main checkout or a locked worktree.
      </p>
      {items.length > 0 && (
        <ul>
          <li>{safe} safe to remove</li>
          <li>{risky} need a look</li>
          <li>{blocked} cannot be removed</li>
        </ul>
      )}
      <button type="button" class="btn pri" onClick={() => clean.open()}>
        Plan the clean-up
      </button>
    </div>
  )
}
