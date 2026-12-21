import type { JSX } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import { ApiError } from '../api/client'
import type { Target } from '../state/store'
import { useServices } from '../workbench/registry'

// The banner of a file at a revision: it is read-only, with a button to the working copy.
export function BlobBanner(props: { target: Target }): JSX.Element | null {
  const { target } = props
  const { api, store } = useServices()
  const ref = target.ref
  const worktree = target.worktree
  const path = target.path
  const [shortSha, setShortSha] = useState('')
  const [missing, setMissing] = useState(false)

  useEffect(() => {
    if (!ref) return
    let dead = false
    setShortSha('')
    setMissing(false)
    void api
      .call('commit show', { worktree, rev: ref })
      .then((c) => {
        if (!dead) setShortSha(c.sha.slice(0, 7))
      })
      .catch(() => {
        // The banner keeps the ref name when the commit does not load.
      })
    void api.call('file read', { worktree, path }).catch((err: unknown) => {
      if (!dead && err instanceof ApiError && err.code === 'not_found') setMissing(true)
    })
    return () => {
      dead = true
    }
  }, [api, worktree, path, ref])

  if (target.kind !== 'code' || !ref) return null
  const line = target.line
  const label = line !== undefined ? `Open the working copy at line ${line}` : 'Open the working copy'
  const open = () => {
    const next: Target = { kind: 'code', worktree, path }
    if (line !== undefined) next.line = line
    store.open(next)
  }
  return (
    <div class="blobbanner" role="status">
      <span>
        You see <span class="mono">{path}</span> at <span class="mono">{ref}</span>
        {shortSha ? (
          <>
            {' '}
            (<span class="mono">{shortSha}</span>)
          </>
        ) : null}
        . This view is read-only.
        {missing ? ' The file is not in the working copy.' : ''}
      </span>
      <button type="button" class="btn sm" disabled={missing} onClick={open}>
        {label}
      </button>
    </div>
  )
}
