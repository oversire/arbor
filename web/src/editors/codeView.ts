import { EditorState } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import type { ApiClient } from '../api/client'
import { baseExtensions, EditAccess, type EditorContext, type EditorExtension } from './extensions'
import { langOf, loadLanguage } from './languages'

// The code view of one file. It reads the file and owns the CodeMirror view.
export class CodeView {
  private view: EditorView | undefined
  private revision = ''
  private queue: Promise<unknown> = Promise.resolve()
  private dead = false
  private readonly access = new EditAccess()

  constructor(
    private readonly parent: HTMLElement,
    private readonly api: ApiClient,
    private readonly ctx: EditorContext,
    private readonly ext: EditorExtension[],
  ) {}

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
      this.api.call('file read', { worktree, path, ...(ref ? { ref } : {}) }),
      this.view ? null : loadLanguage(langOf(path)),
    ])
    if (this.dead) return ''
    if (file.binary) return 'This is a binary file. There is no text to show.'
    if (file.too_large) return `This file is too large to show (${file.size} bytes).`
    if (file.revision === this.revision && this.view) return ''
    this.revision = file.revision
    if (this.view) this.replace(file.text)
    else {
      const state = EditorState.create({
        doc: file.text,
        extensions: baseExtensions(this.ctx, lang, this.ext, this.access),
      })
      this.view = new EditorView({ state, parent: this.parent })
      if (line !== undefined) this.goTo(line)
    }
    return ''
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
