import type { JSX } from 'preact'
import type { NoteKind } from '../api/types'
import { SHAPE } from './notes'

// The kind of a note, as a shape and a word. The color is not the only signal.
export function KindChip(props: { kind: NoteKind }): JSX.Element {
  return (
    <span class={`chip k-${props.kind}`}>
      <span class="shape" aria-hidden="true">
        {SHAPE[props.kind]}
      </span>{' '}
      {props.kind}
    </span>
  )
}
