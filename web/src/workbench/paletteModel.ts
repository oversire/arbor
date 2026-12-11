import { computed, signal } from '@preact/signals'
import type { ApiClient } from '../api/client'
import type { Catalog } from '../api/types'
import { rank, rankCommands } from '../commands/commands'
import { isFileTarget, type Store } from '../state/store'
import type { Registry } from './registry'

export type PaletteItem = {
  id: string
  label: string
  // The CLI line, or "page only".
  hint: string
  keys?: string | undefined
  run(): void | Promise<void>
}

export type PaletteMode = 'all' | 'files'

const MAX_FILES = 50

// The state of the command palette and of the quick open.
export class PaletteModel {
  readonly open = signal(false)
  readonly query = signal('')
  readonly mode = signal<PaletteMode>('all')
  readonly index = signal(0)
  readonly files = signal<{ worktree: string; files: string[] } | undefined>(undefined)
  readonly items = computed(() => this.build())

  constructor(
    private readonly api: ApiClient,
    private readonly store: Store,
    private readonly registry: Registry,
    private readonly catalog: Catalog,
  ) {}

  show(mode: PaletteMode): void {
    this.mode.value = mode
    this.query.value = ''
    this.index.value = 0
    this.open.value = true
    void this.loadFiles()
  }

  toggle(mode: PaletteMode): void {
    if (this.open.peek()) this.hide()
    else this.show(mode)
  }

  hide(): void {
    this.open.value = false
  }

  setQuery(q: string): void {
    this.query.value = q
    this.index.value = 0
  }

  move(by: number): void {
    const n = this.items.peek().length
    if (n > 0) this.index.value = (this.index.peek() + by + n) % n
  }

  async runSelected(): Promise<void> {
    await this.run(this.items.peek()[this.index.peek()])
  }

  async run(item: PaletteItem | undefined): Promise<void> {
    if (!item) return
    this.hide()
    await item.run()
  }

  // The worktree that the quick open lists: the one of the active tab, else the root of a repo.
  private worktree(): string | undefined {
    const tab = this.store.activeTab.peek()
    if (tab && isFileTarget(tab.target)) return tab.target.worktree
    return this.store.root.peek()?.kind === 'repo' ? '.' : undefined
  }

  private async loadFiles(): Promise<void> {
    const worktree = this.worktree()
    if (!worktree) return
    try {
      const list = await this.api.call('file ls', { worktree })
      this.files.value = { worktree, files: list.files }
    } catch {
      this.files.value = undefined
    }
  }

  private build(): PaletteItem[] {
    const raw = this.query.value
    const commandsOnly = raw.startsWith('>')
    const q = (commandsOnly ? raw.slice(1) : raw).trim()
    const items: PaletteItem[] = []
    if (this.mode.value === 'all' || commandsOnly) items.push(...this.commandItems(q))
    if (!commandsOnly && (this.mode.value === 'files' || q)) items.push(...this.fileItems(q))
    return items
  }

  private commandItems(q: string): PaletteItem[] {
    const usable = this.registry.commands().filter((c) => !c.when || c.when(this.store))
    return rankCommands(q, usable).map((c) => ({
      id: `cmd:${c.id}`,
      label: c.title,
      hint: c.op && this.catalog.ops.some((o) => o.name === c.op) ? `arbor ${c.op}` : 'page only',
      keys: c.keys,
      run: () => c.run(this.store),
    }))
  }

  private fileItems(q: string): PaletteItem[] {
    const have = this.files.value
    if (!have) return []
    return rank(q, have.files, (f) => f)
      .slice(0, MAX_FILES)
      .map((path) => ({
        id: `file:${path}`,
        label: path,
        hint: 'arbor file read',
        run: () => this.store.open({ kind: 'code', worktree: have.worktree, path }),
      }))
  }
}
