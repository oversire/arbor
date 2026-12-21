import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import type { RangeFile } from '../state/range'

type StatusInfo = { letter: string; word: string }

function statusOf(status: string): StatusInfo {
  switch (status) {
    case 'added':
      return { letter: 'A', word: 'New' }
    case 'deleted':
      return { letter: 'D', word: 'Deleted' }
    case 'renamed':
      return { letter: 'R', word: 'Renamed' }
    case 'copied':
      return { letter: 'C', word: 'Copied' }
    case 'type_changed':
      return { letter: 'T', word: 'Type changed' }
    case 'untracked':
      return { letter: '?', word: 'Untracked' }
    default:
      return { letter: 'M', word: 'Changed' }
  }
}

// The file list of a commit page or a compare page. Up and Down move, Space selects, Enter opens a diff tab.
export function RangeFiles(props: {
  files: RangeFile[]
  selected?: string
  onSelect(path: string): void
  onOpen(path: string): void
}): JSX.Element {
  const { files, selected, onSelect, onOpen } = props
  const list = useRef<HTMLDivElement>(null)
  const [active, setActive] = useState(() =>
    Math.max(
      0,
      files.findIndex((f) => f.path === selected),
    ),
  )
  useEffect(() => {
    const i = files.findIndex((f) => f.path === selected)
    if (i >= 0) setActive(i)
  }, [selected, files])

  const onKeyDown = (e: KeyboardEvent) => {
    if (files.length === 0) return
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        setActive((i) => Math.min(i + 1, files.length - 1))
        break
      case 'ArrowUp':
        e.preventDefault()
        setActive((i) => Math.max(i - 1, 0))
        break
      case 'Home':
        e.preventDefault()
        setActive(0)
        break
      case 'End':
        e.preventDefault()
        setActive(files.length - 1)
        break
      case ' ':
      case 'Spacebar': {
        e.preventDefault()
        const f = files[active]
        if (f) onSelect(f.path)
        break
      }
      case 'Enter': {
        e.preventDefault()
        const f = files[active]
        if (f) onOpen(f.path)
        break
      }
    }
  }

  if (files.length === 0) return <p class="empty mpad">No changed files.</p>
  return (
    <div
      ref={list}
      class="rflist"
      role="listbox"
      aria-label="Changed files"
      aria-activedescendant={`rf-${active}`}
      tabIndex={0}
      onKeyDown={onKeyDown}
    >
      {files.map((f, i) => {
        const st = statusOf(f.status)
        const cls = ['rf-row']
        if (f.path === selected) cls.push('sel')
        if (i === active) cls.push('cur')
        return (
          <div
            key={f.path}
            id={`rf-${i}`}
            role="option"
            aria-selected={f.path === selected}
            tabIndex={-1}
            class={cls.join(' ')}
            onMouseDown={(e) => {
              e.preventDefault()
              list.current?.focus()
            }}
            onClick={() => {
              setActive(i)
              onSelect(f.path)
            }}
            onKeyDown={(e) => {
              if (e.key !== 'Enter' && e.key !== ' ') return
              e.preventDefault()
              e.stopPropagation()
              if (e.key === 'Enter') onOpen(f.path)
              else {
                setActive(i)
                onSelect(f.path)
              }
            }}
          >
            <span class={`sl st-${st.letter}`} aria-hidden="true">
              {st.letter}
            </span>
            <span class="meta rf-word">{st.word}</span>
            <span class="rf-path">{f.old_path ? `${f.old_path} → ${f.path}` : f.path}</span>
            <span class="meta rf-counts">
              +{f.additions} −{f.deletions}
            </span>
          </div>
        )
      })}
    </div>
  )
}
