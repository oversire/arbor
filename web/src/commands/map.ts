import type { PresetName } from '../codemap/marks'
import type { Finding } from '../codemap/types'
import type { MapScope } from '../views/codemap/model'
import type { Command, Services } from '../workbench/registry'

const SCOPES: { scope: MapScope; title: string }[] = [
  { scope: 'auto', title: 'Code map: pick the scope by the cursor' },
  { scope: 'symbol', title: 'Code map: show the function at the cursor' },
  { scope: 'file', title: 'Code map: show the entry functions of the file' },
  { scope: 'section', title: 'Code map: show the entry functions of the section' },
  { scope: 'entries', title: 'Code map: show the entry points' },
  { scope: 'change', title: 'Code map: show the change' },
]

const PRESETS: { preset: PresetName; title: string }[] = [
  { preset: 'cost', title: 'Code map: show the cost marks' },
  { preset: 'io', title: 'Code map: show the I/O marks only' },
  { preset: 'all', title: 'Code map: show all marks' },
  { preset: 'none', title: 'Code map: show no mark kind' },
]

// The findings of the selected call that are not gains.
function selectedFindings(sv: Services): readonly Finding[] {
  const id = sv.map.selectedRow.value?.row.id
  if (id === undefined) return []
  return (sv.scan.byRow.value.get(id) ?? []).filter((f) => f.risk !== 'gain')
}

export const BACK_KEYS = 'Alt+ArrowLeft'
export const FORWARD_KEYS = 'Alt+ArrowRight'

// The commands of the code map. Each one that reads or writes data names its op.
export function mapCommands(sv: Services): Command[] {
  const { map, store, api } = sv
  const focusWorktree = () => store.focus.peek()?.worktree
  const hasFocus = (s: typeof store) => s.focus.value !== undefined
  const show = (scope: MapScope) => {
    map.setMapScope(scope)
    map.reveal()
  }
  return [
    { id: 'map.toggle', title: 'Show or hide the code map', run: (s) => s.toggle('right') },
    { id: 'map.follow', title: 'Follow the editor or pin the map', run: () => map.toggleFollow() },
    {
      id: 'map.back',
      title: 'Code map: go back',
      keys: BACK_KEYS,
      outsideEditor: true,
      when: () => map.history.canBack.value,
      run: () => map.back(),
    },
    {
      id: 'map.forward',
      title: 'Code map: go forward',
      keys: FORWARD_KEYS,
      outsideEditor: true,
      when: () => map.history.canForward.value,
      run: () => map.forward(),
    },
    ...SCOPES.map<Command>(({ scope, title }) => ({
      id: `map.scope.${scope}`,
      title,
      run: () => show(scope),
    })),
    {
      id: 'map.view.calls',
      title: 'Code map: show the calls',
      run: () => {
        map.setView('calls')
        map.reveal()
      },
    },
    {
      id: 'map.view.map',
      title: 'Code map: show the map',
      run: () => {
        map.setView('map')
        map.reveal()
      },
    },
    {
      id: 'map.view.risks',
      title: 'Code map: show the risks',
      op: 'scan',
      run: () => {
        map.setView('risks')
        map.reveal()
      },
    },
    {
      id: 'map.scan',
      title: 'Scan this worktree for cost risks',
      op: 'scan',
      when: hasFocus,
      run: () => {
        const worktree = focusWorktree()
        if (worktree) sv.scan.open(worktree)
      },
    },
    {
      id: 'scan.accept',
      title: 'Scan: accept the risks of the selected call',
      op: 'scan accept',
      when: () => selectedFindings(sv).some((f) => !f.accepted),
      run: async () => {
        const worktree = focusWorktree()
        const ids = selectedFindings(sv)
          .filter((f) => !f.accepted)
          .map((f) => f.id)
        if (worktree && ids.length > 0) await sv.scan.accept(worktree, ids)
      },
    },
    {
      id: 'scan.reopen',
      title: 'Scan: open the accepted risks of the selected call again',
      op: 'scan reopen',
      when: () => selectedFindings(sv).some((f) => f.accepted),
      run: async () => {
        const worktree = focusWorktree()
        const ids = selectedFindings(sv)
          .filter((f) => f.accepted)
          .map((f) => f.id)
        if (worktree && ids.length > 0) await sv.scan.reopen(worktree, ids)
      },
    },
    {
      id: 'scan.copy',
      title: 'Scan: copy the report as Markdown',
      op: 'scan',
      when: hasFocus,
      run: async (s) => {
        const worktree = focusWorktree()
        if (!worktree) return
        const text = await sv.scan.markdown(worktree)
        if (!text) return
        try {
          await navigator.clipboard.writeText(text)
          s.message.value = 'Copied the scan as Markdown.'
        } catch {
          s.message.value = 'Copy is blocked here.'
        }
      },
    },
    {
      id: 'map.entries',
      title: 'Code map: show all entry points',
      op: 'map outline',
      when: hasFocus,
      run: () => {
        map.showAllEntries()
        map.reveal()
      },
    },
    {
      id: 'map.changesOnly',
      title: 'Code map: show only the changes',
      run: () => map.setChangesOnly(!map.changesOnly.peek()),
    },
    { id: 'map.openAll', title: 'Code map: open all calls', op: 'map outline', run: () => map.openAll() },
    { id: 'map.closeAll', title: 'Code map: close all calls', run: () => map.closeAll() },
    {
      id: 'map.marks',
      title: 'Code map: show or hide the marks',
      op: 'map marks',
      run: () => sv.marks.setOn(!sv.marks.on.peek()),
    },
    ...PRESETS.map<Command>(({ preset, title }) => ({
      id: `map.marks.${preset}`,
      title,
      op: 'map marks',
      run: () => sv.marks.setPreset(preset),
    })),
    {
      id: 'map.flow',
      title: 'Code map: open the flow map',
      op: 'map marks',
      when: hasFocus,
      run: () => map.openTab('flow'),
    },
    {
      id: 'map.tab',
      title: 'Code map: open the calls in a tab',
      when: hasFocus,
      run: () => map.openTab('map'),
    },
    {
      id: 'map.impact',
      title: 'Show what this worktree changes',
      op: 'map impact',
      when: hasFocus,
      run: () => show('change'),
    },
    {
      id: 'map.callers',
      title: 'Show the callers of this function',
      op: 'map outline',
      when: (s) => s.focus.value?.symbol !== undefined,
      run: () => show('symbol'),
    },
    {
      id: 'map.reindex',
      title: 'Index the code map again',
      op: 'map index',
      when: hasFocus,
      run: async (s) => {
        const worktree = s.focus.peek()?.worktree
        if (!worktree) return
        try {
          const r = await api.call('map index', { worktree, force: true })
          s.message.value = `Indexed ${r.symbols} symbols in ${r.took_ms} ms.`
        } catch (err) {
          s.message.value = err instanceof Error ? err.message : String(err)
        }
      },
    },
  ]
}
