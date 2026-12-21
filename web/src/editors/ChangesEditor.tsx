import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { fileOfSub } from '../state/changes'
import { DEFAULT_DIFF, type Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { Split } from '../workbench/Split'
import { ChangesBar } from './ChangesBar'
import { ChangesTree } from './ChangesTree'
import { type DiffStatus, DiffView } from './diffView'

const LOADING: DiffStatus = { note: 'Loading the diff.', generated: false, summary: '' }

function lastFolder(path: string): string {
  const parts = path.split('/').filter((p) => p && p !== '.')
  return parts[parts.length - 1] ?? 'root'
}

// The changes page: the parts, repos and files of a folder, and the diff of the selected file.
export function ChangesEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { api, store, registry, changes: model } = useServices()
  const host = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const [status, setStatus] = useState<DiffStatus>(LOADING)
  const partsKey = (target.changes?.parts ?? []).join('\u0000')
  const base = target.changes?.base
  const sub = target.changes?.file ?? ''
  const layout = target.diff?.layout ?? DEFAULT_DIFF.layout

  useEffect(() => {
    const ac = new AbortController()
    void model.load(target, ac.signal)
    return () => ac.abort()
  }, [model, target.path, partsKey, base])

  const state = model.result.value
  const result = state.state === 'ready' ? state.value : undefined
  const selected = result && sub ? fileOfSub(result, result.folder, sub) : undefined

  useEffect(() => {
    const parent = host.current
    const sc = scroller.current
    if (!parent || !sc || !selected) {
      setStatus(LOADING)
      return
    }
    setStatus(LOADING)
    const diffTarget: Target = {
      kind: 'diff',
      worktree: selected.worktree,
      path: selected.file.path,
      diff: { mode: 'all', base: selected.base, layout },
      ...(target.line !== undefined ? { line: target.line } : {}),
      ...(target.side !== undefined ? { side: target.side } : {}),
    }
    const dv = new DiffView(
      parent,
      sc,
      api,
      (side) => ({ target: diffTarget, store, api, mode: 'diff', side }),
      registry.editorExtensions(),
    )
    const ac = new AbortController()
    const at =
      target.line === undefined
        ? undefined
        : { line: target.line, ...(target.side !== undefined ? { side: target.side } : {}) }
    dv.refresh({ ...DEFAULT_DIFF, mode: 'all', base: selected.base, layout }, false, at, ac.signal)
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
    selected?.worktree,
    selected?.file.path,
    selected?.base,
    sub,
    layout,
    target.line,
    target.side,
    api,
    store,
    registry,
    result?.folder,
  ])

  if (state.state === 'idle' || state.state === 'loading') {
    return <p class="empty mpad">Loading the changes.</p>
  }
  if (state.state === 'error') {
    return (
      <div class="empty mpad" role="alert">
        {state.error.message}{' '}
        <button type="button" class="btn sm" onClick={() => void model.load(target)}>
          Try again
        </button>
      </div>
    )
  }
  const ready = state.value
  const repos = ready.parts.reduce((n, p) => n + p.repos.length, 0)
  return (
    <div class="chg-page">
      <p class="clean-bar chg-totals" role="status">
        {ready.parts.length} parts · {repos} repos · {ready.stats.files} files · +{ready.stats.additions} −
        {ready.stats.deletions}
        {ready.missing.length > 0 && <span class="chg-missing"> Missing: {ready.missing.join(', ')}</span>}
      </p>
      <ChangesBar model={model} />
      <Split id="changes" axis="x" side="start" def={360} min={220} max={760} label="changes list">
        <ChangesTree model={model} selected={sub} />
        <div class="chg-diff">
          {!selected ? (
            <p class="empty mpad">Select a changed file to see its diff.</p>
          ) : (
            <>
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
            </>
          )}
        </div>
      </Split>
    </div>
  )
}

export const changesKind: EditorKind = {
  id: 'changes',
  title: 'Changes',
  canOpen: (t) => t.kind === 'changes',
  component: ChangesEditor,
  label: (t) => `Changes: ${lastFolder(t.path)}`,
}
