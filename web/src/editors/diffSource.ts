import type { ApiClient } from '../api/client'
import type { FileDiff } from '../api/types'
import type { DiffSpec, Target } from '../state/store'

export type DiffLoad =
  | { kind: 'note'; text: string; generated?: boolean }
  | { kind: 'ready'; file: FileDiff; base: string; from: string; oldText: string; newText: string }

// Reads the change of one file: its status, and the text of both sides.
export class DiffSource {
  constructor(private readonly api: ApiClient) {}

  async load(target: Target, spec: DiffSpec, force: boolean, signal?: AbortSignal): Promise<DiffLoad> {
    const opts = signal ? { signal } : {}
    const diff = await this.api.call(
      'diff',
      {
        worktree: target.worktree,
        path: target.path,
        stat: true,
        mode: spec.mode,
        ...(spec.base ? { base: spec.base } : {}),
        ...(spec.commit ? { commit: spec.commit } : {}),
        ...(target.ref ? { ref: target.ref } : {}),
      },
      opts,
    )
    const file = diff.files.find((f) => f.path === target.path)
    if (!file) return { kind: 'note', text: 'This file has no change here.' }
    if (file.binary) return { kind: 'note', text: 'Binary file. There is no text diff.' }
    if (file.truncated) return { kind: 'note', text: 'The diff of this file is too large to show.' }
    if (file.generated && !force) return { kind: 'note', text: 'Generated file.', generated: true }

    return this.sides(target, file, diff.from, diff.to, diff.base.ref, opts)
  }

  private async read(target: Target, path: string, ref: string | undefined, opts: { signal?: AbortSignal }) {
    const f = await this.api.call(
      'file read',
      { worktree: target.worktree, path, ...(ref ? { ref } : {}) },
      opts,
    )
    return f.binary || f.too_large ? undefined : f.text
  }

  private async sides(
    target: Target,
    file: FileDiff,
    from: string,
    to: string,
    base: string,
    opts: { signal?: AbortSignal },
  ): Promise<DiffLoad> {
    const added = file.status === 'added' || file.status === 'untracked'
    const [oldText, newText] = await Promise.all([
      added ? '' : this.read(target, file.old_path || file.path, from, opts),
      file.status === 'deleted' ? '' : this.read(target, file.path, to === 'worktree' ? undefined : to, opts),
    ])
    if (oldText === undefined || newText === undefined) {
      return { kind: 'note', text: 'A side of this file is binary or too large. There is no text diff.' }
    }
    return { kind: 'ready', file, base, from, oldText, newText }
  }
}
