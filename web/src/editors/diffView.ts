import { getChunks, goToNextChunk, goToPreviousChunk, MergeView, unifiedMergeView } from '@codemirror/merge'
import { EditorState, type Extension, Text } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import type { ApiClient } from '../api/client'
import { DEFAULT_DIFF, type DiffSpec } from '../state/store'
import { type DiffLoad, DiffSource } from './diffSource'
import {
  baseExtensions,
  cursorReporter,
  EditAccess,
  type EditorContext,
  type EditorExtension,
} from './extensions'
import { langOf, loadLanguage } from './languages'
import { diffTheme } from './theme'

const COLLAPSE = { margin: 3, minSize: 4 }

// Goes to the next change. After the last change, it goes to the first one.
export function nextHunk(view: EditorView): boolean {
  if (goToNextChunk(view)) return true
  view.dispatch({ selection: { anchor: 0 } })
  return goToNextChunk(view)
}

export function prevHunk(view: EditorView): boolean {
  if (goToPreviousChunk(view)) return true
  view.dispatch({ selection: { anchor: view.state.doc.length } })
  return goToPreviousChunk(view)
}

type Ready = Extract<DiffLoad, { kind: 'ready' }>

// What the page shows next to the views.
export type DiffStatus = { note: string; generated: boolean; summary: string }

const WHAT = {
  all: 'against',
  commits: 'committed, against',
  uncommitted: 'uncommitted, against',
  commit: 'in the commit, against',
} as const

// The diff of one file. It reads the change and owns the CodeMirror views: one unified view, or two views for the split layout.
export class DiffView {
  private unified: EditorView | undefined
  private split: MergeView | undefined
  private data: { ready: Ready; lang: Extension | null } | undefined
  private spec: DiffSpec = DEFAULT_DIFF
  private readonly source: DiffSource

  constructor(
    private readonly parent: HTMLElement,
    private readonly scroller: HTMLElement,
    api: ApiClient,
    private readonly ctx: (side: 'new' | 'old') => EditorContext,
    private readonly ext: EditorExtension[],
  ) {
    this.source = new DiffSource(api)
  }

  // The view that shows the new text.
  private get main(): EditorView | undefined {
    return this.unified ?? this.split?.b
  }

  // Reads the change again and draws it. The scroll place stays after the first draw.
  async refresh(
    spec: DiffSpec,
    force: boolean,
    at?: { line: number; side?: 'old' },
    signal?: AbortSignal,
  ): Promise<DiffStatus> {
    this.spec = spec
    const { target } = this.ctx('new')
    const [res, lang] = await Promise.all([
      this.source.load(target, spec, force, signal),
      loadLanguage(langOf(target.path)),
    ])
    if (signal?.aborted) return this.status()
    if (res.kind === 'note') {
      this.data = undefined
      this.clear()
      return { note: res.text, generated: res.generated === true, summary: '' }
    }
    const first = this.data === undefined
    this.data = { ready: res, lang }
    this.draw(first ? at : undefined, first)
    return this.status()
  }

  setLayout(layout: DiffSpec['layout']): DiffStatus {
    this.spec = { ...this.spec, layout }
    this.draw(undefined, false)
    return this.status()
  }

  private status(): DiffStatus {
    const d = this.data?.ready
    if (!d) return { note: '', generated: false, summary: '' }
    const { mode, layout } = this.spec
    const from = mode === 'uncommitted' ? 'HEAD' : mode === 'commit' ? d.from.slice(0, 7) : d.base
    const rename =
      d.file.old_path && d.file.old_path !== d.file.path ? ` · renamed from ${d.file.old_path}` : ''
    const counts = `+${d.file.additions} −${d.file.deletions}`
    return {
      note: '',
      generated: false,
      summary: `${counts} ${WHAT[mode]} ${from} · ${d.file.status}${rename} · ${layout}`,
    }
  }

  private draw(at: { line: number; side?: 'old' } | undefined, first: boolean): void {
    const d = this.data
    if (!d) return
    const top = this.scroller.scrollTop
    const left = this.scroller.scrollLeft
    this.clear()
    const side = (s: 'new' | 'old'): Extension[] => [
      baseExtensions(this.ctx(s), d.lang, this.ext, new EditAccess()),
      ...(s === 'old' ? [cursorReporter(this.ctx('old'), 'old')] : []),
      diffTheme,
    ]
    const { oldText, newText } = d.ready
    if (this.spec.layout === 'split') {
      this.split = new MergeView({
        a: { doc: oldText, extensions: side('old') },
        b: { doc: newText, extensions: side('new') },
        parent: this.parent,
        highlightChanges: true,
        gutter: true,
        collapseUnchanged: COLLAPSE,
      })
    } else {
      const state = EditorState.create({
        doc: newText,
        extensions: [
          side('new'),
          unifiedMergeView({
            original: oldText,
            highlightChanges: true,
            gutter: true,
            mergeControls: false,
            collapseUnchanged: COLLAPSE,
          }),
        ],
      })
      this.unified = new EditorView({ state, parent: this.parent })
    }
    if (at !== undefined) this.goTo(at.line, at.side ?? 'new')
    else if (!first) {
      this.scroller.scrollTop = top
      this.scroller.scrollLeft = left
    }
  }

  // Goes to a line. On the old side of the unified layout, it goes to the chunk that holds the old line.
  goTo(line: number, side: 'new' | 'old' = 'new'): void {
    if (side === 'new' || this.spec.layout === 'split') {
      this.goToView(side === 'old' ? this.split?.a : this.main, line)
      return
    }
    if (this.unified) this.goToOld(this.unified, line)
  }

  private goToView(view: EditorView | undefined, line: number): void {
    if (!view) return
    const at = view.state.doc.line(Math.min(Math.max(line, 1), view.state.doc.lines))
    this.goToPos(view, at.from)
  }

  private goToPos(view: EditorView, pos: number): void {
    const at = Math.min(Math.max(pos, 0), view.state.doc.length)
    view.dispatch({
      selection: { anchor: at },
      effects: EditorView.scrollIntoView(at, { y: 'center' }),
    })
  }

  private goToOld(view: EditorView, line: number): void {
    const oldText = this.data?.ready.oldText
    if (oldText === undefined) return
    const doc = Text.of(oldText.split('\n'))
    const old = doc.line(Math.min(Math.max(line, 1), doc.lines))
    const chunks = getChunks(view.state)?.chunks ?? []
    let delta = 0
    for (const ch of chunks) {
      if (ch.toA > ch.fromA && old.from >= ch.fromA && old.from < ch.toA) {
        this.goToPos(view, ch.fromB)
        return
      }
      if (ch.toA <= old.from) delta += ch.toB - ch.fromB - (ch.toA - ch.fromA)
    }
    this.goToPos(view, old.from + delta)
  }

  hunk(by: 1 | -1): void {
    const view = this.main
    if (view) (by > 0 ? nextHunk : prevHunk)(view)
  }

  private clear(): void {
    this.unified?.destroy()
    this.split?.destroy()
    this.unified = undefined
    this.split = undefined
  }

  destroy(): void {
    this.clear()
    this.data = undefined
  }
}
