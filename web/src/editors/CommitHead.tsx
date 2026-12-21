import type { JSX } from 'preact'
import { useState } from 'preact/hooks'
import type { CommitDetail } from '../api/types'
import { useServices } from '../workbench/registry'

// The header of a commit page: the subject, the author, the refs, the parents and the body.
export function CommitHead(props: { commit: CommitDetail; worktree: string }): JSX.Element {
  const { commit, worktree } = props
  const { store } = useServices()
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(commit.sha)
      setCopied(true)
    } catch {
      // The clipboard can be blocked. The sha stays in the text.
    }
  }
  return (
    <section class="rg-head" aria-label="Commit">
      <h2 class="rg-subject">{commit.subject}</h2>
      <p class="rg-meta">
        <span class="mono" title={commit.sha}>
          {commit.sha.slice(0, 7)}
        </span>
        <button type="button" class="btn sm" onClick={() => void copy()}>
          {copied ? 'Copied' : 'Copy'}
        </button>
        <span>{commit.author}</span>
        <time dateTime={commit.authored_at} title={commit.authored_at}>
          {new Date(commit.authored_at).toLocaleString()}
        </time>
      </p>
      {commit.refs.length > 0 && (
        <p class="rg-refs">
          {commit.refs.map((r) => (
            <span key={r} class="chip rg-ref">
              {r}
            </span>
          ))}
        </p>
      )}
      {commit.parents.length > 0 && (
        <p class="rg-parents">
          <span class="meta">Parents:</span>{' '}
          {commit.parents.map((p) => (
            <button
              key={p}
              type="button"
              class="btn sm mono"
              title={p}
              onClick={() => store.open({ kind: 'commit', worktree, path: '', ref: p })}
            >
              {p.slice(0, 7)}
            </button>
          ))}
        </p>
      )}
      {commit.body !== '' && <pre class="rg-body">{commit.body}</pre>}
    </section>
  )
}
