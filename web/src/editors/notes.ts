import { type Extension, Prec, type Range, StateEffect, StateField, type Text } from '@codemirror/state'
import {
  Decoration,
  type DecorationSet,
  EditorView,
  GutterMarker,
  gutter,
  ViewPlugin,
  WidgetType,
} from '@codemirror/view'
import { effect, type ReadonlySignal } from '@preact/signals'
import type { NoteKind } from '../api/types'
import { type Composer, KINDS, type NoteView, rangeFromDrag, SHAPE } from '../views/notes'
import type { EditorContext, EditorExtension } from './extensions'

// What the note extension needs from the page. The extension has no other link to the app.
export type NotesBridge = {
  // The notes of this file and side. The composer is the open note form of this file and side.
  notes: ReadonlySignal<NoteView[]>
  composer: ReadonlySignal<Composer | undefined>
  add(range: { line: number; endLine: number }, kind: NoteKind, text: string): Promise<void>
  edit(id: string, ch: { kind?: NoteKind; text?: string }): Promise<void>
  remove(id: string): Promise<void>
  // Opens the form for a range, or for the note with id. Without an argument it closes the form.
  compose(c?: { line: number; endLine: number; id?: string; kind?: NoteKind; text?: string }): void
}

type Data = { notes: NoteView[]; composer: Composer | undefined }
type Field = Data & { deco: DecorationSet }

const setData = StateEffect.define<Data>()
const setHover = StateEffect.define<number>()
const lineMark = Decoration.line({ class: 'cm-note-line' })

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  cls: string,
  text?: string,
): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag)
  e.className = cls
  if (text !== undefined) e.textContent = text
  return e
}

function button(cls: string, text: string, label: string, on: () => void): HTMLButtonElement {
  const b = el('button', cls, text)
  b.type = 'button'
  b.setAttribute('aria-label', label)
  b.addEventListener('click', on)
  return b
}

function chip(kind: NoteKind): HTMLElement {
  const c = el('span', `chip k-${kind}`)
  c.append(el('span', 'shape', SHAPE[kind]), ` ${kind}`)
  c.firstElementChild?.setAttribute('aria-hidden', 'true')
  return c
}

class PlusMarker extends GutterMarker {
  constructor(private readonly line: number) {
    super()
  }

  override eq(other: GutterMarker): boolean {
    return other instanceof PlusMarker && other.line === this.line
  }

  override toDOM(): Node {
    const b = el('button', 'cm-note-plus', '+')
    b.type = 'button'
    b.tabIndex = -1
    b.setAttribute('aria-label', `Add a note on line ${this.line}`)
    return b
  }
}

class NoteWidget extends WidgetType {
  constructor(
    private readonly note: NoteView,
    private readonly bridge: NotesBridge,
  ) {
    super()
  }

  override eq(o: NoteWidget): boolean {
    const a = this.note
    const b = o.note
    return (
      a.id === b.id &&
      a.kind === b.kind &&
      a.text === b.text &&
      a.current_line === b.current_line &&
      a.current_end_line === b.current_end_line
    )
  }

  override toDOM(): HTMLElement {
    const n = this.note
    const box = el('div', `cm-note k-${n.kind}`)
    box.setAttribute('role', 'group')
    box.setAttribute('aria-label', `${n.kind} note on line ${n.current_line}`)
    box.append(
      chip(n.kind),
      el('span', 'cm-note-text', n.text),
      button('cm-note-btn', 'Edit', 'Edit the note', () =>
        this.bridge.compose({
          line: n.current_line,
          endLine: n.current_end_line,
          id: n.id,
          kind: n.kind,
          text: n.text,
        }),
      ),
      button('cm-note-btn', '×', 'Remove the note', () => void this.bridge.remove(n.id)),
    )
    return box
  }

  override ignoreEvent(): boolean {
    return true
  }
}

// The form of a new note, or of an edit. The text that the user types lives in the DOM, so a redraw keeps it.
class FormWidget extends WidgetType {
  constructor(
    private readonly c: Composer,
    private readonly bridge: NotesBridge,
  ) {
    super()
  }

  override eq(o: FormWidget): boolean {
    return o.c.id === this.c.id && o.c.line === this.c.line && o.c.endLine === this.c.endLine
  }

  override toDOM(view: EditorView): HTMLElement {
    const { c, bridge } = this
    const label = c.endLine > c.line ? `lines ${c.line} to ${c.endLine}` : `line ${c.line}`
    const form = el('form', 'cm-note cm-note-form')
    form.setAttribute('aria-label', `Note on ${label}`)
    const kind = el('select', 'cm-note-kind')
    kind.setAttribute('aria-label', 'Kind of the note')
    for (const k of KINDS) {
      const o = el('option', '', `${SHAPE[k]} ${k}`)
      o.value = k
      kind.append(o)
    }
    kind.value = c.kind
    const text = el('textarea', 'cm-note-input')
    text.rows = 3
    text.value = c.text
    text.placeholder = 'Write the note'
    text.setAttribute('aria-label', `Note on ${label}`)
    const close = () => {
      bridge.compose()
      view.focus()
    }
    const save = () => {
      const value = text.value.trim()
      if (value === '') {
        text.focus()
        return
      }
      const k = kind.value as NoteKind
      const done = c.id ? bridge.edit(c.id, { kind: k, text: value }) : bridge.add(c, k, value)
      void done.then(() => view.focus())
    }
    form.addEventListener('submit', (e) => {
      e.preventDefault()
      save()
    })
    form.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        close()
      } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
        e.preventDefault()
        e.stopPropagation()
        save()
      }
    })
    const save1 = el('button', 'btn sm pri', c.id ? 'Save the note' : 'Add the note')
    save1.type = 'submit'
    const cancel = button('btn sm', 'Cancel', 'Cancel the note', close)
    form.append(
      kind,
      text,
      save1,
      cancel,
      el('span', 'cm-note-hint', 'Ctrl+Enter or ⌘+Enter saves. Escape cancels.'),
    )
    requestAnimationFrame(() => text.focus())
    return form
  }

  override ignoreEvent(): boolean {
    return true
  }
}

function clampLine(doc: Text, n: number) {
  return doc.line(Math.min(Math.max(n, 1), doc.lines))
}

function build(doc: Text, d: Data, bridge: NotesBridge): DecorationSet {
  const out: Range<Decoration>[] = []
  for (const n of d.notes) {
    if (d.composer?.id === n.id) continue
    const first = clampLine(doc, n.current_line).number
    const last = clampLine(doc, n.current_end_line)
    for (let i = first; i <= last.number; i++) out.push(lineMark.range(doc.line(i).from))
    out.push(Decoration.widget({ widget: new NoteWidget(n, bridge), block: true, side: 1 }).range(last.to))
  }
  if (d.composer) {
    const at = clampLine(doc, d.composer.endLine)
    out.push(
      Decoration.widget({ widget: new FormWidget(d.composer, bridge), block: true, side: 2 }).range(at.to),
    )
  }
  return Decoration.set(out, true)
}

function noteField(bridge: NotesBridge): StateField<Field> {
  return StateField.define<Field>({
    create: () => ({ notes: [], composer: undefined, deco: Decoration.none }),
    update(value, tr) {
      let next: Data = value
      let changed = tr.docChanged
      for (const e of tr.effects)
        if (e.is(setData)) {
          next = e.value
          changed = true
        }
      return changed ? { ...next, deco: build(tr.state.doc, next, bridge) } : value
    },
    provide: (f) => EditorView.decorations.from(f, (v) => v.deco),
  })
}

// Pushes the notes and the form of the page into the editor.
function syncPlugin(bridge: NotesBridge) {
  return ViewPlugin.define((view) => {
    let dead = false
    const stop = effect(() => {
      const data: Data = { notes: bridge.notes.value, composer: bridge.composer.value }
      // The effect runs while the view is made. Dispatch after that update.
      queueMicrotask(() => {
        if (!dead) view.dispatch({ effects: setData.of(data) })
      })
    })
    return {
      destroy() {
        dead = true
        stop()
      },
    }
  })
}

// The + button on the line under the pointer and on the cursor line. A drag over it gives a range.
function plusGutter(bridge: NotesBridge): Extension {
  const hover = StateField.define<number>({
    create: () => 0,
    update(value, tr) {
      for (const e of tr.effects) if (e.is(setHover)) return e.value
      return value
    },
  })
  const lineOf = (view: EditorView, from: number) => view.state.doc.lineAt(from).number
  return [
    hover,
    Prec.high(
      gutter({
        class: 'cm-notes-gutter',
        lineMarker(view, block) {
          const n = lineOf(view, block.from)
          const cursor = lineOf(view, view.state.selection.main.head)
          return n === view.state.field(hover) || n === cursor ? new PlusMarker(n) : null
        },
        lineMarkerChange: (u) => u.selectionSet || u.startState.field(hover) !== u.state.field(hover),
        initialSpacer: () => new PlusMarker(0),
        domEventHandlers: {
          mousemove(view, block) {
            const n = lineOf(view, block.from)
            if (view.state.field(hover) !== n) view.dispatch({ effects: setHover.of(n) })
            return false
          },
          mouseleave(view) {
            if (view.state.field(hover) !== 0) view.dispatch({ effects: setHover.of(0) })
            return false
          },
          mousedown(view, block, event) {
            if (!(event instanceof MouseEvent) || event.button !== 0) return false
            const from = lineOf(view, block.from)
            const up = (e: MouseEvent) => {
              window.removeEventListener('mouseup', up)
              const pos = view.posAtCoords({ x: e.clientX, y: e.clientY }, false)
              bridge.compose(rangeFromDrag(from, pos === null ? from : lineOf(view, pos)))
            }
            window.addEventListener('mouseup', up)
            event.preventDefault()
            return true
          },
        },
      }),
    ),
  ]
}

// Adds the + gutter, the note widgets and the note form to an editor. bridge gives null for an editor that cannot take notes.
export function notesExtension(bridge: (ctx: EditorContext) => NotesBridge | null): EditorExtension {
  return (ctx) => {
    const b = bridge(ctx)
    if (!b) return []
    return [noteField(b), syncPlugin(b), plusGutter(b)]
  }
}
