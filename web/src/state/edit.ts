import { computed, effect, type ReadonlySignal, signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { Worktree } from '../api/types'
import type { Store, Tab, TabId } from './store'

export type EditStatus = 'editing' | 'saving' | 'conflict' | 'error'

// One file in edit mode. revision is the revision of the file as Arbor last read or wrote it.
export type EditSession = {
  tab: TabId
  revision: string
  original: string
  dirty: boolean
  status: EditStatus
  // The text of the editor, kept while another tab is open.
  buffer?: string
  // The file on disk, when a save found a newer one.
  theirs?: { text: string; revision: string }
  message?: string
  // True when the file on disk changed while the user edits.
  diskChanged?: boolean
}

export type CanEdit = { ok: true } | { ok: false; reason: string }

type Deps = {
  api: ApiClient
  store: Store
  worktree: (id: string) => Worktree | undefined
  confirm?: (text: string) => boolean
}

const DISCARD = 'Discard the changes that are not saved?'

function messageOf(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// The edit mode of the open tabs: the buffers that changed, the saves and the conflicts.
export class EditModel {
  readonly edits = signal<ReadonlyMap<TabId, EditSession>>(new Map())
  readonly anyDirty: ReadonlySignal<boolean>
  // True when config.json lets the user edit a main checkout.
  readonly editMain = signal(false)
  private readonly api: ApiClient
  private readonly store: Store
  private readonly worktree: Deps['worktree']
  private readonly confirm: (text: string) => boolean

  constructor(deps: Deps) {
    this.api = deps.api
    this.store = deps.store
    this.worktree = deps.worktree
    this.confirm = deps.confirm ?? ((t) => window.confirm(t))
    this.anyDirty = computed(() => [...this.edits.value.values()].some((s) => s.dirty))
    this.store.setCloseGuard((id) => this.mayClose(id))
  }

  // Reads the settings each time that another tab opens, and warns before the page closes with unsaved text.
  start(win: Pick<Window, 'addEventListener' | 'removeEventListener'>): () => void {
    const stop = effect(() => {
      void this.store.active.value
      void this.loadSettings()
    })
    const onUnload = (e: BeforeUnloadEvent) => {
      if (this.anyDirty.peek()) e.preventDefault()
    }
    win.addEventListener('beforeunload', onUnload as EventListener)
    return () => {
      stop()
      win.removeEventListener('beforeunload', onUnload as EventListener)
    }
  }

  async loadSettings(): Promise<void> {
    try {
      this.editMain.value = (await this.api.call('config get')).edit_main
    } catch {
      // The settings are only a hint for the buttons. The server checks each write.
    }
  }

  session(tab: TabId): EditSession | undefined {
    return this.edits.value.get(tab)
  }

  // Tells if the tab can go to edit mode, or why it is read-only.
  canEdit(tab: Tab | undefined): CanEdit {
    if (tab?.target.kind !== 'code') return { ok: false, reason: 'read-only' }
    if (tab.target.ref) return { ok: false, reason: 'read-only · ref' }
    const wt = this.worktree(tab.target.worktree)
    if (!wt) return { ok: false, reason: 'read-only · not in a worktree' }
    if (wt.main && !this.editMain.value) return { ok: false, reason: 'read-only · main checkout' }
    return { ok: true }
  }

  // Starts the edit of a tab. text and revision are what the editor shows.
  startEdit(tab: Tab, file: { text: string; revision: string }): boolean {
    if (!this.canEdit(tab).ok) return false
    this.put({ tab: tab.id, revision: file.revision, original: file.text, dirty: false, status: 'editing' })
    return true
  }

  changed(tab: TabId, text: string): void {
    const s = this.session(tab)
    if (!s || s.status === 'saving') return
    const dirty = text !== s.original
    if (dirty !== s.dirty) this.put({ ...s, dirty })
  }

  // Keeps the buffer when the editor goes away for a while.
  stash(tab: TabId, text: string): void {
    const s = this.session(tab)
    if (s) this.put({ ...s, buffer: text })
  }

  // The disk now has this revision. A different one than the session knows means that someone else wrote.
  disk(tab: TabId, revision: string): void {
    const s = this.session(tab)
    if (!s || s.status === 'saving') return
    const diskChanged = revision !== s.revision
    if (diskChanged !== (s.diskChanged === true)) this.put({ ...s, diskChanged })
  }

  // Saves the text. It gives true when the file is on disk.
  async save(tab: Tab, text: string): Promise<boolean> {
    const s = this.session(tab.id)
    if (!s || s.status === 'saving') return false
    return this.write(tab, s, text, s.revision)
  }

  // Writes the text over the file on disk. The revision is the one that the save found.
  async keepMine(tab: Tab, text: string): Promise<boolean> {
    const s = this.session(tab.id)
    if (!s?.theirs) return false
    return this.write(tab, s, text, s.theirs.revision)
  }

  // Ends the edit and gives the text of the file on disk.
  takeTheirs(tab: TabId): { text: string; revision: string } | undefined {
    const theirs = this.session(tab)?.theirs
    this.drop(tab)
    return theirs
  }

  // Goes back from the conflict to the editor. The text of the editor stays.
  backToEditing(tab: TabId): void {
    const s = this.session(tab)
    if (!s) return
    const { theirs: _theirs, ...rest } = s
    this.put({ ...rest, status: 'editing', diskChanged: true })
  }

  // Ends the edit. With text that is not saved, it asks first. It gives false when the user keeps the edit.
  cancel(tab: TabId): boolean {
    const s = this.session(tab)
    if (!s) return true
    if (s.dirty && !this.confirm(DISCARD)) return false
    this.drop(tab)
    return true
  }

  private async write(tab: Tab, s: EditSession, text: string, ifMatch: string): Promise<boolean> {
    this.put({ ...s, status: 'saving' })
    const { worktree, path } = tab.target
    try {
      const res = await this.api.call(
        'file write',
        { worktree, path, if_match: ifMatch, content: text },
        { ifMatch },
      )
      const { theirs: _theirs, buffer: _buffer, ...rest } = s
      this.put({
        ...rest,
        revision: res.revision,
        original: text,
        dirty: false,
        status: 'editing',
        message: 'Saved.',
      })
      this.store.message.value = `Saved ${path}.`
      return true
    } catch (err) {
      await this.fail(tab, s, err)
      return false
    }
  }

  private async fail(tab: Tab, s: EditSession, err: unknown): Promise<void> {
    if (!(err instanceof ApiError) || err.code !== 'conflict') {
      this.put({ ...s, status: 'error', message: messageOf(err) })
      return
    }
    try {
      const { worktree, path } = tab.target
      const theirs = await this.api.call('file read', { worktree, path })
      this.put({
        ...s,
        status: 'conflict',
        theirs: { text: theirs.text, revision: theirs.revision },
        message: err.message,
      })
    } catch (readErr) {
      this.put({ ...s, status: 'error', message: messageOf(readErr) })
    }
  }

  private mayClose(id: TabId): boolean {
    const s = this.session(id)
    if (!s) return true
    if (s.dirty && !this.confirm(DISCARD)) return false
    this.drop(id)
    return true
  }

  private put(s: EditSession): void {
    this.edits.value = new Map(this.edits.peek()).set(s.tab, s)
  }

  private drop(tab: TabId): void {
    const next = new Map(this.edits.peek())
    next.delete(tab)
    this.edits.value = next
  }
}
