import { computed, effect, type ReadonlySignal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { ArborEvent, Note, NoteBook, NoteKind } from '../api/types'
import type { NotesBridge } from '../editors/notes'
import { DEFAULT_DIFF, type DiffSpec, isFileTarget, type Store } from '../state/store'
import type { ExplorerModel } from './explorerModel'

export type NoteView = Note & { worktree: string }

export type NoteSide = 'new' | 'old'

export type NewNoteInput = {
  kind: NoteKind
  text: string
  path: string
  side: NoteSide
  line: number
  endLine: number
}

// The note form that the page shows: a new note, or the edit of the note with id.
export type Composer = {
  worktree: string
  path: string
  side: NoteSide
  line: number
  endLine: number
  kind: NoteKind
  text: string
  id?: string
}

// A note on a symbol, for example a scan finding.
export type SymbolNote = { path: string; line: number; symbol: string; kind: NoteKind; text: string }

type Scope = 'worktree' | 'group'

export const KINDS: NoteKind[] = ['must', 'should', 'question', 'nit']

// The shape tells the kind, so the color is not the only signal.
export const SHAPE: Record<NoteKind, string> = { must: '!!', should: '!', nit: '·', question: '?' }

const COPIED = 'Copied. Paste it into your agent.'
const BLOCKED = 'Copy is blocked here. Select the text.'
const STALE = 'The notes changed. Try again.'

// Turns the two lines of a drag over the line numbers into a range.
export function rangeFromDrag(a: number, b: number): { line: number; endLine: number } {
  return { line: Math.min(a, b), endLine: Math.max(a, b) }
}

// The notes that an editor shows: line notes of its file and side. An outdated note has no line, so only the panel lists it.
export function notesForSide(notes: NoteView[], path: string, side: NoteSide): NoteView[] {
  return notes.filter(
    (n) => n.path === path && n.side === side && !n.outdated && n.current_line > 0 && n.target !== 'file',
  )
}

// Tells if an editor can take notes. The text of the editor must be the file on disk (side new) or at the merge base (side old).
export function canNote(
  target: { ref?: string; diff?: Partial<DiffSpec> | undefined },
  mode: 'code' | 'diff',
  side: NoteSide,
): boolean {
  if (target.ref) return false
  if (mode === 'code') return side === 'new'
  const spec = { ...DEFAULT_DIFF, ...target.diff }
  if (side === 'old') return spec.mode === 'all' && spec.layout === 'split'
  return spec.mode === 'all' || spec.mode === 'uncommitted'
}

// The line of a note on the page: the current line, or the stored line for an outdated note.
export function noteLine(n: Note): number {
  return n.outdated ? n.line : n.current_line || n.line
}

// Gives "repo/file:line · Symbol". prefix is the repo name, for the group scope.
export function noteLocation(n: Note, prefix = ''): string {
  const head = n.path ? (prefix ? `${prefix}/${n.path}` : n.path) : 'The whole change'
  const line = noteLine(n)
  return `${head}${n.path && line > 0 ? `:${line}` : ''}${n.symbol ? ` · ${n.symbol}` : ''}`
}

function sortNotes(books: NoteView[][]): NoteView[] {
  return books.flatMap((list) =>
    [...list].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : noteLine(a) - noteLine(b))),
  )
}

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// The review notes of the open worktree, or of its group.
export class NotesModel {
  readonly books = signal<ReadonlyMap<string, NoteBook>>(new Map())
  readonly scope = signal<Scope>('worktree')
  readonly composer = signal<Composer | undefined>(undefined)
  readonly promptText = signal('')
  readonly copyMessage = signal('')
  readonly worktree: ReadonlySignal<string | undefined>
  // The worktrees of the shown notes.
  readonly ids: ReadonlySignal<string[]>
  // True when the group has more than one worktree.
  readonly grouped: ReadonlySignal<boolean>
  readonly current: ReadonlySignal<NoteView[]>
  readonly count: ReadonlySignal<number>

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
    private readonly explorer: Pick<ExplorerModel, 'groupOf'>,
  ) {
    this.worktree = computed(() => {
      const t = this.store.activeTab.value?.target
      return isFileTarget(t) && t?.worktree ? t.worktree : undefined
    })
    this.grouped = computed(() => {
      const w = this.worktree.value
      return w !== undefined && this.explorer.groupOf(w).length > 1
    })
    this.ids = computed(() => {
      const w = this.worktree.value
      if (w === undefined) return []
      return this.scope.value === 'group' && this.grouped.value ? this.explorer.groupOf(w) : [w]
    })
    this.current = computed(() =>
      sortNotes(
        this.ids.value.map((worktree) =>
          (this.books.value.get(worktree)?.notes ?? []).map((n) => ({ ...n, worktree })),
        ),
      ),
    )
    this.count = computed(() => this.current.value.length)
  }

  // Loads the notes of the shown worktrees, and loads them again when a change event comes. It gives a stop function.
  start(): () => void {
    const stops = [
      effect(() => {
        for (const id of this.ids.value) if (!this.books.peek().has(id)) void this.load(id)
      }),
      effect(() => this.api.watch(this.ids.value, (ev) => void this.onEvent(ev))),
    ]
    return () => {
      for (const stop of stops) stop()
    }
  }

  async onEvent(ev: ArborEvent): Promise<void> {
    if (ev.kind === 'notes.changed' && ev.worktree && this.ids.peek().includes(ev.worktree)) {
      await this.load(ev.worktree)
    } else if (ev.kind === 'resync') {
      await Promise.all(this.ids.peek().map((id) => this.load(id)))
    }
  }

  async load(worktree: string): Promise<void> {
    try {
      const book = await this.api.call('note ls', { worktree })
      this.books.value = new Map(this.books.peek()).set(worktree, book)
    } catch (err) {
      this.store.message.value = messageOf(err)
    }
  }

  async add(worktree: string, n: NewNoteInput): Promise<void> {
    const ok = await this.write(worktree, (opts) =>
      this.api.call(
        'note add',
        {
          worktree,
          text: n.text,
          kind: n.kind,
          target: 'line',
          path: n.path,
          side: n.side,
          line: n.line,
          end_line: n.endLine,
        },
        opts,
      ),
    )
    if (ok) this.composer.value = undefined
  }

  // Adds one symbol note for each item, in order. A failed write stops the list. It gives the count of added notes.
  async addSymbolNotes(worktree: string, list: readonly SymbolNote[]): Promise<number> {
    let n = 0
    for (const x of list) {
      const ok = await this.write(worktree, (opts) =>
        this.api.call(
          'note add',
          {
            worktree,
            text: x.text,
            kind: x.kind,
            target: 'symbol',
            symbol: x.symbol,
            path: x.path,
            line: x.line,
            end_line: x.line,
          },
          opts,
        ),
      )
      if (!ok) break
      n++
    }
    return n
  }

  async edit(worktree: string, id: string, ch: { kind?: NoteKind; text?: string }): Promise<void> {
    const ok = await this.write(worktree, (opts) => this.api.call('note edit', { worktree, id, ...ch }, opts))
    if (ok) this.composer.value = undefined
  }

  async remove(worktree: string, id: string): Promise<void> {
    await this.write(worktree, (opts) => this.api.call('note rm', { worktree, id }, opts))
  }

  async closeRound(worktree: string): Promise<void> {
    await this.write(worktree, (opts) => this.api.call('note close', { worktree }, opts))
  }

  // Closes the round of each shown worktree that has notes.
  async closeShown(): Promise<void> {
    for (const id of this.ids.peek()) {
      if ((this.books.peek().get(id)?.notes.length ?? 0) > 0) await this.closeRound(id)
    }
  }

  // Gives the prompt text of the shown worktree, or of its group.
  async prompt(): Promise<string> {
    const worktree = this.worktree.peek()
    if (worktree === undefined) return ''
    const scope = this.grouped.peek() ? this.scope.peek() : 'worktree'
    return (await this.api.call('prompt', { worktree, scope })).text
  }

  async refreshPrompt(): Promise<void> {
    try {
      this.promptText.value = await this.prompt()
    } catch (err) {
      this.store.message.value = messageOf(err)
    }
  }

  // Copies the prompt. If the browser blocks the copy, it shows the text, so the user can select it.
  async copyPrompt(): Promise<void> {
    if (this.count.peek() === 0) {
      this.copyMessage.value = 'There are no notes to copy.'
      return
    }
    try {
      this.promptText.value = await this.prompt()
    } catch (err) {
      this.store.message.value = messageOf(err)
      return
    }
    try {
      await navigator.clipboard.writeText(this.promptText.peek())
      this.copyMessage.value = COPIED
    } catch {
      this.store.bottomView.value = 'prompt'
      if (!this.store.panels.peek().bottom) this.store.toggle('bottom')
      this.copyMessage.value = BLOCKED
    }
  }

  // Opens the file of a note at its line.
  open(n: NoteView): void {
    if (!n.path) return
    const line = noteLine(n)
    this.store.open({ kind: 'code', worktree: n.worktree, path: n.path, ...(line > 0 ? { line } : {}) })
  }

  // Opens the note form on the line of the cursor in the active tab.
  composeAtCursor(): void {
    const tab = this.store.activeTab.peek()
    if (!tab) return
    const { target } = tab
    if (!target.worktree || !canNote(target, target.kind === 'diff' ? 'diff' : 'code', 'new')) {
      this.store.message.value = 'This view cannot take notes. Open the file on disk.'
      return
    }
    const line = this.store.cursor.peek()?.line ?? target.line ?? 1
    this.composer.value = {
      worktree: target.worktree,
      path: target.path,
      side: 'new',
      line,
      endLine: line,
      kind: 'should',
      text: '',
    }
  }

  // Opens the file at a line and shows the note form there. The editor bridge shows the form.
  composeAt(worktree: string, at: { path: string; line: number; text?: string; kind?: NoteKind }): void {
    this.store.open({ kind: 'code', worktree, path: at.path, line: at.line })
    this.composer.value = {
      worktree,
      path: at.path,
      side: 'new',
      line: at.line,
      endLine: at.line,
      kind: at.kind ?? 'should',
      text: at.text ?? '',
    }
  }

  // The link between the notes and one editor. It gives null when the editor cannot take notes.
  bridgeFor(ctx: {
    target: { worktree: string; path: string; ref?: string; diff?: Partial<DiffSpec> | undefined }
    mode: 'code' | 'diff'
    side: NoteSide
  }): NotesBridge | null {
    const { target, mode, side } = ctx
    if (!target.worktree || !canNote(target, mode, side)) return null
    const { worktree, path } = target
    return {
      notes: computed(() =>
        notesForSide(this.current.value, path, side).filter((n) => n.worktree === worktree),
      ),
      composer: computed(() => {
        const c = this.composer.value
        return c && c.worktree === worktree && c.path === path && c.side === side ? c : undefined
      }),
      add: (range, kind, text) => this.add(worktree, { ...range, kind, text, path, side }),
      edit: (id, ch) => this.edit(worktree, id, ch),
      remove: (id) => this.remove(worktree, id),
      compose: (c) => {
        this.composer.value = c ? { kind: 'should', text: '', ...c, worktree, path, side } : undefined
      },
    }
  }

  // Runs a write with the revision of the book. On a conflict, it loads the book again and tells the user.
  private async write(
    worktree: string,
    run: (opts: { ifMatch: string } | undefined) => Promise<unknown>,
  ): Promise<boolean> {
    const revision = this.books.peek().get(worktree)?.revision
    try {
      await run(revision === undefined ? undefined : { ifMatch: revision })
      await this.load(worktree)
      return true
    } catch (err) {
      this.store.message.value = err instanceof ApiError && err.code === 'conflict' ? STALE : messageOf(err)
      await this.load(worktree)
      return false
    }
  }
}
