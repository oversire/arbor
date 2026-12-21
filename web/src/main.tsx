import { render } from 'preact'
import { ApiClient, ApiError } from './api/client'
import type { Resolved } from './api/types'
import { bindKeys, coreCommands } from './commands/commands'
import { ActiveEditor } from './editors/activeEditor'
import { changesKind } from './editors/ChangesEditor'
import { cleanPlanKind } from './editors/CleanPlanEditor'
import { codeKind } from './editors/CodeEditor'
import { codeMapKind } from './editors/CodeMapEditor'
import { commitKind } from './editors/CommitEditor'
import { compareKind } from './editors/CompareEditor'
import { diffKind } from './editors/DiffEditor'
import { flowMapKind } from './editors/FlowMapEditor'
import { notesExtension } from './editors/notes'
import { scanKind } from './editors/ScanEditor'
import { ChangesModel } from './state/changes'
import { CleanModel } from './state/clean'
import { EditModel } from './state/edit'
import { RangeModel } from './state/range'
import { createStore } from './state/store'
import { openUrl, syncUrl } from './state/url'
import { WorkspacesModel } from './state/workspaces'
import { CleanView } from './views/CleanView'
import { codeMapView } from './views/codemap/CodeMapPanel'
import { syncBrowserHistory } from './views/codemap/history'
import { MapStatus } from './views/codemap/MapStatus'
import { MarksModel } from './views/codemap/marksModel'
import { MapModel } from './views/codemap/model'
import { ScanModel } from './views/codemap/scanModel'
import { Explorer } from './views/Explorer'
import { ExplorerModel } from './views/explorerModel'
import { NotesPanel } from './views/NotesPanel'
import { NotesStatus } from './views/NotesStatus'
import { NotesModel } from './views/notes'
import { PromptPanel } from './views/PromptPanel'
import { EditStatus } from './workbench/EditStatus'
import { NoWorkspace } from './workbench/NoWorkspace'
import { PaletteModel } from './workbench/paletteModel'
import { Registry, type Services, WorkbenchContext } from './workbench/registry'
import { Workbench } from './workbench/Workbench'
import { WorkspaceList } from './workbench/WorkspaceList'
import './workbench.css'

const FILE_ICON = 'M5 3h9l5 5v13H5z M14 3v5h5'
const CLEAN_ICON = 'M4 7h16 M9 7V4h6v3 M6 7l1 13h10l1-13 M10 11v5 M14 11v5'

// Gives the local path of an address pathname. It expands ~ with the home folder.
function localPath(pathname: string, home: string): string {
  const parts = pathname
    .split('/')
    .filter(Boolean)
    .map((p) => {
      try {
        return decodeURIComponent(p)
      } catch {
        return p
      }
    })
  if (parts[0] === '~' && home) return [home.replace(/\/+$/, ''), ...parts.slice(1)].join('/')
  return `/${parts.join('/')}`
}

async function start(host: HTMLElement): Promise<void> {
  const token = document.querySelector('meta[name="arbor-token"]')?.getAttribute('content') ?? ''
  const home = document.querySelector('meta[name="arbor-home"]')?.getAttribute('content') ?? ''
  const api = new ApiClient({ token })
  const store = createStore({ storage: localStorage })
  store.home.value = home
  if (window.location.pathname === '/') {
    render(<WorkspaceList model={new WorkspacesModel(api)} home={home} />, host)
    return
  }
  let resolved: Resolved
  try {
    resolved = await openUrl(store, api, window)
  } catch (err) {
    if (err instanceof ApiError && err.code === 'not_found') {
      render(
        <NoWorkspace
          path={localPath(window.location.pathname, home)}
          model={new WorkspacesModel(api)}
          home={home}
        />,
        host,
      )
      return
    }
    throw err
  }
  api.setWorkspace(resolved.workspace)
  const ops = await api.call('ops')
  store.root.value = { path: ops.root, kind: 'folder', version: ops.version }
  const registry = new Registry()
  const explorer = new ExplorerModel(api, store)
  const palette = new PaletteModel(api, store, registry, ops)
  const active = new ActiveEditor()
  const notes = new NotesModel(api, store, explorer)
  const map = new MapModel(api, store, explorer, { storage: localStorage })
  const marks = new MarksModel(api, store, map, { storage: localStorage })
  const scan = new ScanModel(api, store, map, explorer)
  const edit = new EditModel({ api, store, worktree: (id) => explorer.worktree(id) })
  const clean = new CleanModel({ api, store })
  const changes = new ChangesModel(api, store, explorer)
  const range = new RangeModel(api, store)
  const workspaces = new WorkspacesModel(api)
  const services: Services = {
    api,
    store,
    registry,
    ops,
    explorer,
    palette,
    active,
    notes,
    map,
    marks,
    scan,
    edit,
    clean,
    changes,
    range,
    workspaces,
  }

  registry.addView({
    id: 'explorer',
    place: 'side',
    title: 'Explorer',
    icon: FILE_ICON,
    order: 10,
    component: Explorer,
  })
  registry.addView({
    id: 'clean',
    place: 'side',
    title: 'Clean up',
    icon: CLEAN_ICON,
    order: 20,
    component: CleanView,
  })
  registry.addView({ id: 'notes', place: 'bottom', title: 'Notes', order: 10, component: NotesPanel })
  registry.addView({ id: 'prompt', place: 'bottom', title: 'Prompt', order: 20, component: PromptPanel })
  registry.addView({ ...codeMapView, order: 10 })
  registry.addStatus({ id: 'codemap', align: 'right', order: 5, component: MapStatus })
  registry.addStatus({ id: 'notes', align: 'right', order: 10, component: NotesStatus })
  registry.addStatus({ id: 'edit', align: 'left', order: 10, component: EditStatus })
  registry.addEditorExtension(notesExtension((ctx) => notes.bridgeFor(ctx)))
  registry.addEditor(codeKind)
  registry.addEditor(diffKind)
  registry.addEditor(cleanPlanKind)
  registry.addEditor(flowMapKind)
  registry.addEditor(codeMapKind)
  registry.addEditor(scanKind)
  registry.addEditor(changesKind)
  registry.addEditor(commitKind)
  registry.addEditor(compareKind)
  for (const c of coreCommands(services)) registry.addCommand(c)

  syncUrl(store, api, window)
  syncBrowserHistory(map, store, window)
  bindKeys(window, services)
  explorer.start()
  changes.start()
  notes.start()
  map.start()
  marks.start()
  scan.start()
  edit.start(window)
  render(
    <WorkbenchContext.Provider value={services}>
      <Workbench />
    </WorkbenchContext.Provider>,
    host,
  )
}

const host = document.getElementById('app')
if (host) {
  start(host).catch((err: unknown) => {
    render(
      <p role="alert">Arbor could not start: {err instanceof Error ? err.message : String(err)}</p>,
      host,
    )
  })
}
