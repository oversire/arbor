import type { MapScope } from '../views/codemap/model'
import type { Command, Services } from '../workbench/registry'

const SCOPES: { scope: MapScope; title: string }[] = [
  { scope: 'auto', title: 'Code map: pick the scope by the cursor' },
  { scope: 'symbol', title: 'Code map: show the function at the cursor' },
  { scope: 'file', title: 'Code map: show the entry functions of the file' },
  { scope: 'section', title: 'Code map: show the entry functions of the section' },
  { scope: 'change', title: 'Code map: show the change' },
]

// The commands of the code map. Each one that reads or writes data names its op.
export function mapCommands(sv: Services): Command[] {
  const { map, store, api } = sv
  const hasFocus = (s: typeof store) => s.focus.value !== undefined
  const show = (scope: MapScope) => {
    map.setMapScope(scope)
    map.reveal()
  }
  return [
    { id: 'map.toggle', title: 'Show or hide the code map', run: (s) => s.toggle('right') },
    { id: 'map.follow', title: 'Follow the editor or pin the map', run: () => map.toggleFollow() },
    ...SCOPES.map<Command>(({ scope, title }) => ({
      id: `map.scope.${scope}`,
      title,
      run: () => show(scope),
    })),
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
