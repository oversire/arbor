import type { JSX } from 'preact'
import type { Candidate } from '../api/types'
import { CleanChip } from './CleanChip'

type Props = {
  item: Candidate
  selected: boolean
  typed: string
  onToggle(): void
  onType(text: string): void
}

function when(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleDateString()
}

// One worktree of the plan: the check box, the names, the signals and (for a risky one) the box for the branch name.
export function CleanRow(props: Props): JSX.Element {
  const { item, selected, typed } = props
  const wt = item.worktree
  const why = item.reasons.join(' ')
  const risky = selected && item.needs_force
  return (
    <tr class={item.blocked ? 'blocked' : ''}>
      <td>
        <input
          type="checkbox"
          checked={selected}
          disabled={item.blocked}
          aria-label={`Select ${wt.id}`}
          title={item.blocked ? why : undefined}
          onChange={props.onToggle}
        />
      </td>
      <td class="mono">{wt.id}</td>
      <td class="mono">{wt.branch || (wt.detached ? 'detached' : '')}</td>
      <td>
        <span class="chips">
          {item.signals.map((s) => (
            <CleanChip key={s} signal={s} />
          ))}
        </span>
        {why && <div class="why">{why}</div>}
        {risky && (
          <label class="typed">
            Type the branch name to remove it
            <input
              class="typed-in"
              type="text"
              value={typed}
              placeholder={wt.branch}
              autocomplete="off"
              spellcheck={false}
              onInput={(e) => props.onType(e.currentTarget.value)}
            />
          </label>
        )}
      </td>
      <td>{when(item.last_change)}</td>
    </tr>
  )
}
