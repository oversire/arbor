import type { JSX } from 'preact'
import { useEffect } from 'preact/hooks'
import { diffTarget, pickFile } from '../state/range'
import type { Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { Split } from '../workbench/Split'
import { RangeDiff } from './RangeDiff'
import { RangeFiles } from './RangeFiles'

// The compare page: the two refs, the commits, the changed files and the diff of the selected file.
export function CompareEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { range, store } = useServices()
  const base = target.diff?.base
  useEffect(() => {
    const ac = new AbortController()
    void range.load(target, ac.signal)
    return () => ac.abort()
  }, [range, target.worktree, target.ref, base])

  const state = range.head.value
  const files = range.files.value
  const selected = pickFile(files, target.path)
  const head = state.state === 'ready' && state.value.kind === 'compare' ? state.value : undefined

  if (state.state === 'error') {
    return (
      <div class="empty mpad" role="alert">
        {state.error.message}{' '}
        <button type="button" class="btn sm" onClick={() => void range.load(target)}>
          Try again
        </button>
      </div>
    )
  }
  if (!head) return <p class="empty mpad">Loading the comparison.</p>

  const baseRef = base ?? head.base.ref
  const headRef = head.head || target.ref || ''
  const word = head.commits.length === 1 ? 'commit' : 'commits'
  const onSelect = (path: string) => range.select(path)
  const onOpen = (path: string) => {
    const file = pickFile(files, path)
    if (file) store.open(diffTarget(target, file))
  }
  return (
    <div class="range-page">
      <section class="rg-head" aria-label="Compare">
        <h2 class="rg-subject mono">{`${baseRef}...${headRef}`}</h2>
        <p class="rg-meta">
          <span>
            merge base <span class="mono">{head.base.merge_base.slice(0, 7)}</span>
          </span>
          <span>
            {head.commits.length} {word}
          </span>
        </p>
        {head.commits.length > 0 && (
          <ol class="rg-commits">
            {head.commits.map((c) => (
              <li key={c.sha} class="rg-commit-item">
                <button
                  type="button"
                  class="rg-commit"
                  title={c.sha}
                  onClick={() =>
                    store.open({ kind: 'commit', worktree: target.worktree, path: '', ref: c.sha })
                  }
                >
                  <span class="mono">{c.sha.slice(0, 7)}</span> {c.subject}
                </button>{' '}
                <span class="meta">{c.author}</span>
              </li>
            ))}
          </ol>
        )}
      </section>
      <Split id="range" axis="x" side="start" def={320} min={220} max={760} label="compare files">
        <RangeFiles
          files={files}
          {...(selected ? { selected: selected.path } : {})}
          onSelect={onSelect}
          onOpen={onOpen}
        />
        {selected ? (
          <RangeDiff target={target} file={selected} />
        ) : (
          <p class="empty mpad">This comparison changes no files.</p>
        )}
      </Split>
    </div>
  )
}

export const compareKind: EditorKind = {
  id: 'compare',
  title: 'Compare',
  canOpen: (t) => t.kind === 'compare',
  component: CompareEditor,
  label: (t) => `${t.diff?.base ?? ''}...${t.ref ?? ''}`,
}
