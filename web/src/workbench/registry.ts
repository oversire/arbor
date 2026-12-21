import { type ComponentType, createContext } from 'preact'
import { useContext } from 'preact/hooks'
import type { ApiClient } from '../api/client'
import type { OpName } from '../api/ops.gen'
import type { Catalog } from '../api/types'
import type { ActiveEditor } from '../editors/activeEditor'
import type { EditorExtension } from '../editors/extensions'
import type { ChangesModel } from '../state/changes'
import type { CleanModel } from '../state/clean'
import type { EditModel } from '../state/edit'
import type { RangeModel } from '../state/range'
import type { Store, Target } from '../state/store'
import type { WorkspacesModel } from '../state/workspaces'
import type { MarksModel } from '../views/codemap/marksModel'
import type { MapModel } from '../views/codemap/model'
import type { ScanModel } from '../views/codemap/scanModel'
import type { ExplorerModel } from '../views/explorerModel'
import type { NotesModel } from '../views/notes'
import type { PaletteModel } from './paletteModel'

export interface View {
  id: string
  place: 'side' | 'right' | 'bottom'
  title: string
  // SVG path data on a 24 by 24 grid.
  icon?: string
  order?: number
  component: ComponentType
  // Controls in the head of the panel, after the title.
  actions?: ComponentType
}

export interface EditorKind {
  id: string
  title: string
  canOpen(t: Target): boolean
  component: ComponentType<{ target: Target }>
  // The live title of the tab. A page tab uses it.
  label?(t: Target, sv: Services): string
}

export interface Command {
  id: string
  title: string
  keys?: string
  op?: OpName
  // The keys do not run in a code editor, where the editor uses the same keys.
  outsideEditor?: boolean
  when?(s: Store): boolean
  run(s: Store): void | Promise<void>
}

export interface StatusItem {
  id: string
  align: 'left' | 'right'
  order: number
  component: ComponentType
}

const byOrder = <T extends { order?: number }>(a: T, b: T) => (a.order ?? 100) - (b.order ?? 100)

// The extension points of the workbench. main.tsx makes the only instance.
export class Registry {
  private readonly viewList: View[] = []
  private readonly editorList: EditorKind[] = []
  private readonly commandList: Command[] = []
  private readonly statusList: StatusItem[] = []
  private readonly extensionList: EditorExtension[] = []

  addView(v: View): void {
    this.viewList.push(v)
  }

  addEditor(e: EditorKind): void {
    this.editorList.push(e)
  }

  addCommand(c: Command): void {
    this.commandList.push(c)
  }

  addStatus(s: StatusItem): void {
    this.statusList.push(s)
  }

  addEditorExtension(e: EditorExtension): void {
    this.extensionList.push(e)
  }

  views(place: View['place']): View[] {
    return this.viewList.filter((v) => v.place === place).sort(byOrder)
  }

  editorFor(t: Target): EditorKind | undefined {
    return this.editorList.find((e) => e.canOpen(t))
  }

  commands(): Command[] {
    return [...this.commandList]
  }

  status(align: StatusItem['align']): StatusItem[] {
    return this.statusList.filter((s) => s.align === align).sort((a, b) => a.order - b.order)
  }

  editorExtensions(): EditorExtension[] {
    return [...this.extensionList]
  }
}

export type Services = {
  api: ApiClient
  store: Store
  registry: Registry
  ops: Catalog
  explorer: ExplorerModel
  palette: PaletteModel
  active: ActiveEditor
  notes: NotesModel
  map: MapModel
  marks: MarksModel
  scan: ScanModel
  edit: EditModel
  clean: CleanModel
  changes: ChangesModel
  range: RangeModel
  workspaces: WorkspacesModel
}

export const WorkbenchContext = createContext<Services | null>(null)

export function useServices(): Services {
  const s = useContext(WorkbenchContext)
  if (!s) throw new Error('useServices: no WorkbenchContext')
  return s
}
