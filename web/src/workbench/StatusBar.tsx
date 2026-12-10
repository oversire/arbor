import type { JSX } from 'preact'
import { useServices } from './registry'

const LANGS: Record<string, string> = {
  go: 'Go',
  ts: 'TypeScript',
  tsx: 'TypeScript',
  js: 'JavaScript',
  jsx: 'JavaScript',
  mjs: 'JavaScript',
  swift: 'Swift',
  py: 'Python',
  md: 'Markdown',
  json: 'JSON',
  yml: 'YAML',
  yaml: 'YAML',
  sql: 'SQL',
  sh: 'Shell',
  css: 'CSS',
  html: 'HTML',
  rs: 'Rust',
}

function langOf(path: string): string {
  const ext = path.includes('.') ? path.slice(path.lastIndexOf('.') + 1).toLowerCase() : ''
  return LANGS[ext] ?? 'Plain text'
}

export function StatusBar(): JSX.Element {
  const { store, registry, explorer } = useServices()
  const tab = store.activeTab.value
  const wt = tab ? explorer.worktree(tab.target.worktree) : undefined
  const st = wt?.status
  const cursor = store.cursor.value
  const slot = (align: 'left' | 'right') =>
    registry.status(align).map((s) => {
      const Item = s.component
      return <Item key={s.id} />
    })
  return (
    <footer class="wb-status">
      {wt && (
        <>
          <span>
            ⎇ {wt.branch || 'detached'}
            {st && st.ahead_of_base > 0 ? ` ↑${st.ahead_of_base}` : ''}
          </span>
          {st?.base.ref && <span>base {st.base.ref}</span>}
        </>
      )}
      {tab?.target.ref && <span class="badge">▣ read-only</span>}
      {slot('left')}
      <span class="sp" role="status" aria-live="polite">
        {store.message.value}
      </span>
      {tab && (
        <>
          <span>{cursor ? `Ln ${cursor.line}, Col ${cursor.col}` : 'Ln -, Col -'}</span>
          <span>{langOf(tab.target.path)}</span>
        </>
      )}
      {slot('right')}
      <span>{window.location.host}</span>
    </footer>
  )
}
