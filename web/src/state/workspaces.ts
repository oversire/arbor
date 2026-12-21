import { signal } from '@preact/signals'
import { type ApiClient, ApiError } from '../api/client'
import type { WorkspaceRow } from '../api/types'
import type { Loadable } from './store'

const FORBIDDEN = 'Arbor needs the token to add a folder. Open the page from arbor open.'

function cleanFolder(p: string): string {
  const trimmed = p.replace(/\/+$/, '')
  return trimmed === '' ? '/' : trimmed
}

function parentOf(p: string): string {
  const i = p.lastIndexOf('/')
  return i <= 0 ? '/' : p.slice(0, i)
}

function isFile(p: string): boolean {
  const base = p.slice(p.lastIndexOf('/') + 1)
  return base.includes('.')
}

// Writes the home folder as ~.
export function shortPath(path: string, home: string): string {
  const p = cleanFolder(path)
  const h = cleanFolder(home)
  if (!home || h === '/') return p
  if (p === h) return '~'
  if (p.startsWith(`${h}/`)) return `~${p.slice(h.length)}`
  return path
}

// The folders of the Add buttons for a path in no workspace: its folder, then its parent.
// A trailing slash names a folder. It drops / and the home folder.
export function addChoices(path: string, home: string): string[] {
  const p = cleanFolder(path)
  const folder = path.endsWith('/') || !isFile(p) ? p : parentOf(p)
  const h = cleanFolder(home)
  const out: string[] = []
  for (const c of [folder, parentOf(folder)]) {
    if (c === '/' || (home && c === h) || out.includes(c)) continue
    out.push(c)
  }
  return out
}

function errorOf(err: unknown): ApiError {
  if (err instanceof ApiError) return err
  return new ApiError('internal', err instanceof Error ? err.message : String(err), 0)
}

function messageOf(err: unknown): string {
  if (err instanceof ApiError && err.code === 'forbidden') return FORBIDDEN
  return err instanceof Error ? err.message : String(err)
}

// The list of workspaces of the hub and the calls that add or remove one.
export class WorkspacesModel {
  readonly list = signal<Loadable<WorkspaceRow[]>>({ state: 'idle' })
  readonly message = signal('')

  constructor(private readonly api: ApiClient) {}

  async load(): Promise<void> {
    this.list.value = { state: 'loading' }
    try {
      const value = await this.api.call('workspace ls')
      this.list.value = { state: 'ready', value: value.workspaces }
    } catch (err) {
      this.list.value = { state: 'error', error: errorOf(err) }
    }
  }

  async add(path: string): Promise<boolean> {
    this.message.value = ''
    try {
      await this.api.call('workspace add', { path })
      await this.load()
      return true
    } catch (err) {
      this.message.value = messageOf(err)
      return false
    }
  }

  async remove(root: string): Promise<boolean> {
    this.message.value = ''
    try {
      await this.api.call('workspace rm', { path: root })
      await this.load()
      return true
    } catch (err) {
      this.message.value = messageOf(err)
      return false
    }
  }
}
