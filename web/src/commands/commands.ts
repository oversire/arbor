import type { Store } from '../state/store'
import type { ExplorerModel } from '../views/explorerModel'
import type { Command, Services } from '../workbench/registry'
import { cleanCommands } from './clean'
import { diffCommands } from './diffCommands'
import { editCommands } from './edit'
import { mapCommands } from './map'

type KeyEventLike = Pick<KeyboardEvent, 'key' | 'code' | 'ctrlKey' | 'metaKey' | 'altKey' | 'shiftKey'>

const CODES: Record<string, string> = { '[': 'BracketLeft', ']': 'BracketRight' }

function codeOf(key: string): string | undefined {
  if (/^[a-z]$/i.test(key)) return `Key${key.toUpperCase()}`
  if (/^[0-9]$/.test(key)) return `Digit${key}`
  return CODES[key]
}

// A command can have more than one key spec, split by a space: "c Mod+Alt+N".
export function keySpecs(keys: string): string[] {
  return keys.split(' ').filter(Boolean)
}

// Tests a key event against a spec such as "Mod+K" or "Alt+]". Mod is Meta on a Mac and Ctrl on other systems.
export function matchKeys(e: KeyEventLike, keys: string, mac: boolean): boolean {
  const parts = keys.split('+')
  const key = parts.pop() ?? ''
  const mods = new Set(parts)
  const mod = mods.has('Mod')
  if (e.metaKey !== (mods.has('Meta') || (mod && mac))) return false
  if (e.ctrlKey !== (mods.has('Ctrl') || (mod && !mac))) return false
  if (e.altKey !== mods.has('Alt')) return false
  const plain = /^[a-z0-9]$/i.test(key)
  if (mods.has('Shift') ? !e.shiftKey : plain && e.shiftKey) return false
  if (e.key.toLowerCase() === key.toLowerCase()) return true
  // With Alt, the key of a Mac is another character. Use the physical key.
  return e.altKey && e.code === codeOf(key)
}

// Shows a key spec for the platform: "⌘K" on a Mac, "Ctrl+K" on other systems.
export function formatKeys(keys: string, mac: boolean): string {
  const specs = keySpecs(keys)
  if (specs.length > 1) return specs.map((k) => formatKeys(k, mac)).join(' or ')
  const names = mac
    ? { Mod: '⌘', Alt: '⌥', Shift: '⇧', Ctrl: '⌃', Meta: '⌘' }
    : { Mod: 'Ctrl', Alt: 'Alt', Shift: 'Shift', Ctrl: 'Ctrl', Meta: 'Meta' }
  const all: Record<string, string> = { ...names, ArrowLeft: '←', ArrowRight: '→' }
  const parts = keys.split('+').map((p) => all[p] ?? p.toUpperCase())
  return parts.join(mac ? '' : '+')
}

// Ranks by text: a prefix match first, then a word-start match, then a substring match. Order stays stable.
export function rank<T>(query: string, list: T[], text: (t: T) => string): T[] {
  const q = query.trim().toLowerCase()
  if (!q) return list
  const scored: { item: T; score: number }[] = []
  for (const item of list) {
    const t = text(item).toLowerCase()
    const score = scoreOf(t, q)
    if (score >= 0) scored.push({ item, score })
  }
  return scored.sort((a, b) => a.score - b.score).map((s) => s.item)
}

function scoreOf(text: string, q: string): number {
  if (text.startsWith(q)) return 0
  const base = text.slice(text.lastIndexOf('/') + 1)
  if (base.startsWith(q)) return 1
  if (new RegExp(`[\\s/_.-]${escapeRe(q)}`).test(text)) return 2
  return text.includes(q) ? 3 : -1
}

function escapeRe(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export function rankCommands(query: string, list: Command[]): Command[] {
  return rank(query, list, (c) => c.title)
}

function changesFolder(explorer: ExplorerModel | undefined): string {
  const key = explorer?.focused?.value
  if (!key) return '.'
  const node = explorer.nodeOf(key)
  if (!node) return '.'
  if (node.kind === 'group') return node.key.startsWith('g:') ? node.key.slice(2) : node.path || '.'
  if (node.kind === 'worktree') return node.worktree || '.'
  if (node.kind === 'dir') {
    const parts: string[] = []
    if (node.worktree) parts.push(node.worktree)
    if (node.path) parts.push(node.path)
    return parts.join('/') || '.'
  }
  return '.'
}

export function coreCommands(sv: Services): Command[] {
  const { store, explorer, palette } = sv
  const scope = (id: 'folder' | 'worktrees' | 'branches', title: string): Command => ({
    id: `explorer.scope.${id}`,
    title,
    run: (s) => {
      s.setScope(id)
      s.sideView.value = 'explorer'
      if (!s.panels.value.side) s.toggle('side')
    },
  })
  const step =
    (by: number): Command['run'] =>
    (s) => {
      const tabs = s.tabs.value
      const at = tabs.findIndex((t) => t.id === s.active.value)
      const next = tabs[(at + by + tabs.length) % tabs.length]
      if (next) s.activate(next.id)
    }
  const hasTabs = (s: typeof store) => s.tabs.value.length > 0
  return [
    { id: 'palette.open', title: 'Show the commands', keys: 'Mod+K', run: () => palette.toggle('all') },
    {
      id: 'file.quickOpen',
      title: 'Go to file',
      keys: 'Mod+P',
      op: 'file ls',
      run: () => palette.show('files'),
    },
    {
      id: 'scan.refresh',
      title: 'Rescan the start folder',
      op: 'worktree ls',
      run: () => explorer.refresh(true),
    },
    {
      id: 'changes.open',
      title: 'Show the changes of this folder',
      op: 'changes',
      run: (s) => {
        s.open({ kind: 'changes', worktree: '', path: changesFolder(explorer), changes: { parts: [] } })
      },
    },
    {
      id: 'view.side.toggle',
      title: 'Show or hide the side bar',
      keys: 'Mod+B',
      run: (s) => s.toggle('side'),
    },
    {
      id: 'view.bottom.toggle',
      title: 'Show or hide the bottom panel',
      keys: 'Mod+J',
      run: (s) => s.toggle('bottom'),
    },
    {
      id: 'view.right.toggle',
      title: 'Show or hide the right panel',
      keys: 'Mod+Alt+B',
      run: (s) => s.toggle('right'),
    },
    {
      id: 'tab.close',
      title: 'Close the tab',
      keys: 'Alt+W',
      when: hasTabs,
      run: (s) => {
        const id = s.active.value
        if (id) s.close(id)
      },
    },
    { id: 'tab.next', title: 'Next tab', keys: 'Alt+]', when: hasTabs, run: step(1) },
    { id: 'tab.prev', title: 'Previous tab', keys: 'Alt+[', when: hasTabs, run: step(-1) },
    scope('folder', 'Explorer: show the folder'),
    scope('worktrees', 'Explorer: show the worktrees'),
    scope('branches', 'Explorer: show the branches'),
    {
      id: 'explorer.changedOnly',
      title: 'Explorer: show changed files only',
      run: (s) => {
        s.changedOnly.value = !s.changedOnly.value
      },
    },
    ...diffCommands(sv),
    ...cleanCommands(sv),
    ...editCommands(sv),
    ...noteCommands(sv),
    ...mapCommands(sv),
    { id: 'help.keys', title: 'Show the keyboard shortcuts', keys: '?', run: () => palette.show('all') },
  ]
}

// The commands of the review notes. The key c needs a read-only editor, so it never types in a field.
function noteCommands(sv: Services): Command[] {
  const { notes } = sv
  const inEditor = (s: Store) => ['code', 'diff'].includes(s.activeTab.value?.target.kind ?? '')
  return [
    {
      id: 'note.add',
      title: 'Add a note on this line',
      keys: 'c Mod+Alt+N',
      op: 'note add',
      when: inEditor,
      run: () => notes.composeAtCursor(),
    },
    {
      id: 'note.copyPrompt',
      title: 'Copy the notes as a prompt',
      keys: 'y',
      op: 'prompt',
      run: () => notes.copyPrompt(),
    },
    {
      id: 'note.closeRound',
      title: 'Close the review round',
      op: 'note close',
      run: () => notes.closeShown(),
    },
    {
      id: 'view.notes',
      title: 'Show the notes',
      run: (s) => {
        s.bottomView.value = 'notes'
        if (!s.panels.value.bottom) s.toggle('bottom')
      },
    },
  ]
}

// A read-only editor takes no text, so the shortcuts work in it.
function isEditable(t: EventTarget | null): boolean {
  return (
    t instanceof HTMLElement &&
    t.closest('[aria-readonly="true"]') === null &&
    t.closest('input, textarea, select, [contenteditable=""], [contenteditable="true"]') !== null
  )
}

// Tells if a key spec of a command can run at the target. In an editable field, only a key with Mod runs.
export function keyAllowed(
  spec: string,
  c: Pick<Command, 'outsideEditor'>,
  at: { editable: boolean; editor: boolean },
): boolean {
  if (at.editable && !spec.includes('Mod')) return false
  if (c.outsideEditor && at.editor) return false
  return true
}

// Runs the command of each key.
export function bindKeys(win: Window, sv: Services): () => void {
  const mac = /Mac|iPhone|iPad/.test(win.navigator.platform)
  const onKey = (e: KeyboardEvent) => {
    const editable = isEditable(e.target)
    const editor = e.target instanceof Element && e.target.closest('.cm-editor') !== null
    for (const c of sv.registry.commands()) {
      if (!c.keys || (c.when && !c.when(sv.store))) continue
      const hit = keySpecs(c.keys).some((k) => keyAllowed(k, c, { editable, editor }) && matchKeys(e, k, mac))
      if (!hit) continue
      e.preventDefault()
      void c.run(sv.store)
      return
    }
  }
  win.addEventListener('keydown', onKey)
  return () => win.removeEventListener('keydown', onKey)
}
