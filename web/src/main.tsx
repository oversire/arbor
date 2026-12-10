import { render } from 'preact'
import { ApiClient } from './api/client'
import { bindKeys, coreCommands } from './commands/commands'
import { ActiveEditor } from './editors/activeEditor'
import { codeKind } from './editors/CodeEditor'
import { diffKind } from './editors/DiffEditor'
import { createStore } from './state/store'
import { applyUrl, syncUrl } from './state/url'
import { Explorer } from './views/Explorer'
import { ExplorerModel } from './views/explorerModel'
import { PaletteModel } from './workbench/paletteModel'
import { Registry, type Services, WorkbenchContext } from './workbench/registry'
import { Workbench } from './workbench/Workbench'
import './workbench.css'

const FILE_ICON = 'M5 3h9l5 5v13H5z M14 3v5h5'

async function start(host: HTMLElement): Promise<void> {
  const token = document.querySelector('meta[name="arbor-token"]')?.getAttribute('content') ?? ''
  const api = new ApiClient({ token })
  const ops = await api.call('ops')
  const store = createStore({ storage: localStorage })
  store.root.value = { path: ops.root, kind: 'folder', version: ops.version }
  const registry = new Registry()
  const explorer = new ExplorerModel(api, store)
  const palette = new PaletteModel(api, store, registry, ops)
  const active = new ActiveEditor()
  const services: Services = { api, store, registry, ops, explorer, palette, active }

  registry.addView({
    id: 'explorer',
    place: 'side',
    title: 'Explorer',
    icon: FILE_ICON,
    order: 10,
    component: Explorer,
  })
  registry.addEditor(codeKind)
  registry.addEditor(diffKind)
  for (const c of coreCommands(services)) registry.addCommand(c)

  applyUrl(store, window)
  syncUrl(store, window)
  bindKeys(window, services)
  explorer.start()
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
