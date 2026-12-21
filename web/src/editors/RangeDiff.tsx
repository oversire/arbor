import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { diffTarget, type RangeFile } from '../state/range'
import { DEFAULT_DIFF, type Target } from '../state/store'
import { useServices } from '../workbench/registry'
import { type DiffStatus, DiffView } from './diffView'

const LOADING: DiffStatus = { note: 'Loading the diff.', generated: false, summary: '' }

// The diff pane of a commit page or a compare page: the diff of the selected file.
export function RangeDiff(props: { target: Target; file: RangeFile }): JSX.Element {
  const { target, file } = props
  const { api, store, registry } = useServices()
  const host = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const [status, setStatus] = useState<DiffStatus>(LOADING)
  const base = target.diff?.base
  const layout = target.diff?.layout ?? DEFAULT_DIFF.layout

  useEffect(() => {
    const parent = host.current
    const sc = scroller.current
    if (!parent || !sc) return
    const dt = diffTarget(target, file)
    const spec = { ...DEFAULT_DIFF, ...dt.diff }
    const dv = new DiffView(
      parent,
      sc,
      api,
      (side) => ({ target: dt, store, api, mode: 'diff', side }),
      registry.editorExtensions(),
    )
    const ac = new AbortController()
    const at =
      target.line === undefined
        ? undefined
        : { line: target.line, ...(target.side !== undefined ? { side: target.side } : {}) }
    setStatus(LOADING)
    dv.refresh(spec, false, at, ac.signal)
      .then((s) => {
        if (!ac.signal.aborted) setStatus(s)
      })
      .catch((err: unknown) => {
        if (!ac.signal.aborted)
          setStatus({ ...LOADING, note: err instanceof Error ? err.message : String(err) })
      })
    return () => {
      ac.abort()
      dv.destroy()
    }
  }, [
    target.kind,
    target.worktree,
    target.ref,
    target.path,
    target.line,
    target.side,
    base,
    layout,
    file.path,
    api,
    store,
    registry,
  ])

  return (
    <div class="chg-diff">
      {status.summary && (
        <p class="dsum" role="status">
          {status.summary}
        </p>
      )}
      {status.note && (
        <p class="welcome" role="status">
          {status.note}
        </p>
      )}
      <div class="dv-scroll" ref={scroller}>
        <div class="ed-host" ref={host} />
      </div>
    </div>
  )
}
