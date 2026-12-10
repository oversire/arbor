import type { JSX } from 'preact'
import type { CleanSignal } from '../api/types'

// Each signal has a shape and a text, so the color is never the only signal.
const CHIPS: Record<CleanSignal, { mark: string; text: string; tone: string }> = {
  gone: { mark: '✕', text: 'Folder gone', tone: 'ver' },
  merged: { mark: '✓', text: 'Merged', tone: 'grn' },
  no_commits: { mark: '○', text: 'No commits', tone: 'sky' },
  idle: { mark: '◇', text: 'Idle', tone: 'mute' },
  dirty: { mark: '●', text: 'Dirty', tone: 'org' },
  unpushed: { mark: '↑', text: 'Unpushed', tone: 'pur' },
  locked: { mark: '▲', text: 'Locked', tone: 'ver' },
  main: { mark: '■', text: 'Main checkout', tone: 'blu' },
}

export function CleanChip(props: { signal: CleanSignal }): JSX.Element {
  const c = CHIPS[props.signal]
  return (
    <span class={`chip ${c.tone}`}>
      <span aria-hidden="true">{c.mark}</span> {c.text}
    </span>
  )
}
