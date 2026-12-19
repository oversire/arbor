import { searchPanelOpen } from '@codemirror/search'
import { EditorState, type Extension } from '@codemirror/state'
import { EditorView, keymap } from '@codemirror/view'
import type { ApiClient } from '../api/client'
import { baseExtensions, EditAccess, type EditorContext, type EditorExtension } from './extensions'
import { langOf, loadLanguage } from './languages'

// What the edit mode needs from the view. Each hook is optional.
export type CodeHooks = {
  onChange?(text: string): void
  // The file on disk has this revision, and the buffer is in edit mode.
  onDisk?(revision: string): void
  onEscape?(): void
}

// The code view of one file. It reads the file and owns the CodeMirror view.
export class CodeView {
  private view: EditorView | undefined
  private revision = ''
  private queue: Promise<unknown> = Promise.resolve()
  private dead = false
  private editing = false
  private readonly access = new EditAccess()

  constructor(
    private readonly parent: HTMLElement,
    private readonly api: ApiClient,
    private readonly ctx: EditorContext,
    private readonly ext: EditorExtension[],
    private readonly hooks: CodeHooks = {},
  ) {}

  // The text and the revision that the view shows. It is undefined when there is no text view.
  snapshot(): { text: string; revision: string } | undefined {
    return this.view ? { text: this.view.state.doc.toString(), revision: this.revision } : undefined
  }

  text(): string {
    return this.view?.state.doc.toString() ?? ''
  }

  setEditable(on: boolean): void {
    this.editing = on
    if (!this.view) return
    this.access.set(this.view, !on)
    if (on) this.view.focus()
  }

  // Shows text with a known revision, and leaves edit mode.
  setText(text: string, revision: string): void {
    this.editing = false
    if (this.view) {
      this.access.set(this.view, true)
      this.replace(text)
    }
    this.revision = revision
  }

  // Takes the revision of a save, so the next read of the same file changes nothing.
  markSaved(revision: string): void {
    this.revision = revision
  }

  // Shows the text again after the edit ended. The next read puts the file on disk back.
  discard(original: string): void {
    this.setText(original, '')
  }

  // Goes back to edit mode with the buffer that the editor kept.
  resume(buffer: string): void {
    this.replace(buffer)
    this.setEditable(true)
  }

  // Reads the file and shows it. It gives a note when there is no text to show, else "".
  // A later call replaces only the changed part of the text.
  refresh(line?: number): Promise<string> {
    const next = this.queue.then(() => this.load(line))
    this.queue = next.catch(() => undefined)
    return next
  }

  private async load(line?: number): Promise<string> {
    const { worktree, path, ref } = this.ctx.target
    const [file, lang] = await Promise.all([
      this.api.call('file read', {
        ...(worktree ? { worktree } : {}),
        path,
        ...(ref ? { ref } : {}),
      }),
      this.view ? null : loadLanguage(langOf(path)),
    ])
    if (this.dead) return ''
    if (file.binary) return 'This is a binary file. There is no text to show.'
    if (file.too_large) return `This file is too large to show (${file.size} bytes).`
    if (this.editing && this.view) {
      this.hooks.onDisk?.(file.revision)
      return ''
    }
    if (file.revision === this.revision && this.view) return ''
    this.revision = file.revision
    if (this.view) this.replace(file.text)
    else {
      const state = EditorState.create({
        doc: file.text,
        extensions: [this.editKeys(), baseExtensions(this.ctx, lang, this.ext, this.access)],
      })
      this.view = new EditorView({ state, parent: this.parent })
      if (line !== undefined) this.goTo(line)
    }
    return ''
  }

  // Reports the text while the edit mode is on. Escape asks the page to leave the edit mode.
  private editKeys(): Extension {
    return [
      EditorView.updateListener.of((u) => {
        if (u.docChanged && this.editing) this.hooks.onChange?.(u.state.doc.toString())
      }),
      keymap.of([
        {
          key: 'Escape',
          run: (view) => {
            if (!this.editing || searchPanelOpen(view.state)) return false
            this.hooks.onEscape?.()
            return true
          },
        },
      ]),
    ]
  }

  goTo(line: number): void {
    const view = this.view
    if (!view) return
    const at = view.state.doc.line(Math.min(Math.max(line, 1), view.state.doc.lines))
    view.dispatch({
      selection: { anchor: at.from },
      effects: EditorView.scrollIntoView(at.from, { y: 'center' }),
    })
  }

  // Replaces only the changed middle of the text, so the selection maps and the scroll place stays.
  private replace(next: string): void {
    const view = this.view
    if (!view) return
    const prev = view.state.doc.toString()
    let start = 0
    const max = Math.min(prev.length, next.length)
    while (start < max && prev.charCodeAt(start) === next.charCodeAt(start)) start++
    let end = 0
    while (
      end < max - start &&
      prev.charCodeAt(prev.length - 1 - end) === next.charCodeAt(next.length - 1 - end)
    )
      end++
    view.dispatch({
      changes: { from: start, to: prev.length - end, insert: next.slice(start, next.length - end) },
    })
  }

  destroy(): void {
    this.dead = true
    this.view?.destroy()
    this.view = undefined
  }
}
