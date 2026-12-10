import type { JSX } from 'preact'
import { useServices } from './registry'

// The worktree, the path (each part reveals itself in the explorer) and the symbol under the cursor.
export function Breadcrumb(): JSX.Element | null {
  const { store, explorer } = useServices()
  const tab = store.activeTab.value
  if (!tab) return null
  const { target } = tab
  const parts = target.path.split('/').filter(Boolean)
  const name = explorer.worktree(target.worktree)?.name ?? target.worktree
  const reveal = (n: number) => {
    store.sideView.value = 'explorer'
    if (!store.panels.value.side) store.toggle('side')
    void explorer.reveal({ ...target, path: parts.slice(0, n).join('/') }, n < parts.length)
  }
  return (
    <nav class="crumb" aria-label="Path of the file">
      <ol>
        <li class="coc" title={target.worktree}>
          <button type="button" onClick={() => reveal(0)}>
            {name}
          </button>
          {target.ref && <span class="ref"> @ {target.ref}</span>}
        </li>
        {parts.map((part, i) => (
          <li key={parts.slice(0, i + 1).join('/')}>
            <span aria-hidden="true"> › </span>
            <button
              type="button"
              aria-current={i === parts.length - 1 ? 'page' : undefined}
              onClick={() => reveal(i + 1)}
            >
              {part}
            </button>
          </li>
        ))}
        {store.symbol.value && (
          <li>
            <span aria-hidden="true"> › </span>
            <code class="sym">{store.symbol.value}</code>
          </li>
        )}
      </ol>
    </nav>
  )
}
