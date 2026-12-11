import type { JSX } from 'preact'
import { rootFileCells } from '../../codemap/marks'
import { useServices } from '../../workbench/registry'
import { waiting } from './MapBody'

// The own files of the root. A click opens the file in the editor, and the map stays on the list.
export function RootFiles(): JSX.Element {
  const { map, marks } = useServices()
  const level = marks.level.value
  if (level.state !== 'ready') return waiting(level, () => map.reload(), 'Loading the files.')
  const open = map.rootFile.value
  const files = rootFileCells(level.value.cells)
  return (
    <div class="rfiles mpad">
      <h4 class="rfh">Files in the root · A click opens the file</h4>
      {files.length === 0 && <p class="empty">The root has no own files.</p>}
      {files.map((c) => (
        <button
          key={c.id}
          type="button"
          class="rfile"
          aria-current={c.id === open ? 'true' : undefined}
          onClick={() => map.openRootFile(c.id)}
        >
          <svg width="12" height="14" viewBox="0 0 12 14" aria-hidden="true">
            <path d="M1.5 1h6l3 3v9h-9z" fill="none" stroke="currentColor" stroke-width="1.2" />
          </svg>
          <span class="rfn">{c.name}</span>
          {c.changed > 0 && <span class="ch">~ changed</span>}
        </button>
      ))}
      {open !== undefined && (
        <p class="rfopen" role="status">
          Opened {open.split('/').pop()} in the editor. The map stays here.
        </p>
      )}
    </div>
  )
}
