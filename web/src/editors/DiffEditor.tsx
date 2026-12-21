import { effect } from '@preact/signals'
import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { DEFAULT_DIFF, type Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { type DiffStatus, DiffView } from './diffView'

export { nextHunk, prevHunk } from './diffView'

const LOADING: DiffStatus = { note: 'Loading the diff.', generated: false, summary: '' }

export function DiffEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { api, store, registry, explorer, active } = useServices()
  const spec = { ...DEFAULT_DIFF, ...target.diff }
  const host = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const view = useRef<DiffView | null>(null)
  const layout = useRef(spec.layout)
  const [status, setStatus] = useState(LOADING)
  const [forced, setForced] = useState(false)
  layout.current = spec.layout

  useEffect(() => {
    const parent = host.current
    const sc = scroller.current
    if (!parent || !sc) return
    const dv = new DiffView(
      parent,
      sc,
      api,
      (side) => ({ target, store, api, mode: 'diff', side }),
      registry.editorExtensions(),
    )
    view.current = dv
    const detach = active.attach({ kind: 'diff', hunk: (by) => dv.hunk(by) })
    return () => {
      detach()
      dv.destroy()
      view.current = null
    }
  }, [target.worktree, target.path, target.ref, api, store, registry, active])

  useEffect(() => {
    const dv = view.current
    if (!dv) return
    const ac = new AbortController()
    const read = (first: boolean) =>
      dv
        .refresh(
          { ...DEFAULT_DIFF, ...target.diff, layout: layout.current },
          forced,
          first && target.line !== undefined
            ? { line: target.line, ...(target.side !== undefined ? { side: target.side } : {}) }
            : undefined,
          ac.signal,
        )
        .then((s) => !ac.signal.aborted && setStatus(s))
        .catch((err: unknown) => {
          if (!ac.signal.aborted)
            setStatus({ ...LOADING, note: err instanceof Error ? err.message : String(err) })
        })
    void read(true)
    const seen = explorer.changes.peek().n
    const stop = effect(() => {
      const c = explorer.changes.value
      if (c.n !== seen && (!c.worktree || c.worktree === target.worktree)) void read(false)
    })
    return () => {
      ac.abort()
      stop()
    }
  }, [target.worktree, target.path, target.ref, spec.mode, spec.base, spec.commit, forced, api, explorer])

  useEffect(() => {
    const dv = view.current
    if (dv) setStatus((s) => (s.summary ? dv.setLayout(spec.layout) : s))
  }, [spec.layout])

  return (
    <div class="ed dv">
      {status.summary && (
        <p class="dsum" role="status">
          {status.summary}
        </p>
      )}
      {status.note && (
        <p class="welcome" role="status">
          {status.note}
          {status.generated && (
            <>
              {' '}
              <button type="button" class="btn sm" onClick={() => setForced(true)}>
                Show the diff
              </button>
            </>
          )}
        </p>
      )}
      <div class="dv-scroll" ref={scroller}>
        <div class="ed-host" ref={host} />
      </div>
    </div>
  )
}

export const diffKind: EditorKind = {
  id: 'diff',
  title: 'Diff',
  canOpen: (t) => t.kind === 'diff',
  component: DiffEditor,
}
