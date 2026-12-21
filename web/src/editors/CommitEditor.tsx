import type { JSX } from 'preact'
import { useEffect } from 'preact/hooks'
import { diffTarget, pickFile } from '../state/range'
import type { Target } from '../state/store'
import type { EditorKind } from '../workbench/registry'
import { useServices } from '../workbench/registry'
import { Split } from '../workbench/Split'
import { CommitHead } from './CommitHead'
import { RangeDiff } from './RangeDiff'
import { RangeFiles } from './RangeFiles'

// The commit page: the commit header, the changed files and the diff of the selected file.
export function CommitEditor(props: { target: Target }): JSX.Element {
  const { target } = props
  const { range, store } = useServices()
  useEffect(() => {
    const ac = new AbortController()
    void range.load(target, ac.signal)
    return () => ac.abort()
  }, [range, target.worktree, target.ref])

  const state = range.head.value
  const files = range.files.value
  const selected = pickFile(files, target.path)
  const commit = state.state === 'ready' && state.value.kind === 'commit' ? state.value.commit : undefined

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
  if (!commit) return <p class="empty mpad">Loading the commit.</p>

  const onSelect = (path: string) => range.select(path)
  const onOpen = (path: string) => {
    const file = pickFile(files, path)
    if (file) store.open(diffTarget(target, file))
  }
  return (
    <div class="range-page">
      <CommitHead commit={commit} worktree={target.worktree} />
      <Split id="range" axis="x" side="start" def={320} min={220} max={760} label="commit files">
        <RangeFiles
          files={files}
          {...(selected ? { selected: selected.path } : {})}
          onSelect={onSelect}
          onOpen={onOpen}
        />
        {selected ? (
          <RangeDiff target={target} file={selected} />
        ) : (
          <p class="empty mpad">This commit changes no files.</p>
        )}
      </Split>
    </div>
  )
}

export const commitKind: EditorKind = {
  id: 'commit',
  title: 'Commit',
  canOpen: (t) => t.kind === 'commit',
  component: CommitEditor,
  label: (t) => `Commit ${(t.ref ?? '').slice(0, 7)}`,
}
