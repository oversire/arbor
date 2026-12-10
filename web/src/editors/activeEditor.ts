// What the commands can ask of the open editor. An editor sets its handle when it mounts.
export interface EditorHandle {
  kind: 'code' | 'diff'
  // Moves to the next change (1) or the previous change (-1).
  hunk?(by: 1 | -1): void
  // The edit mode of the code editor.
  edit?(): Promise<void>
  save?(): Promise<void>
  cancel?(): void
}

export class ActiveEditor {
  private handle: EditorHandle | undefined

  get(): EditorHandle | undefined {
    return this.handle
  }

  // Gives a function that clears the handle, if it is still this one.
  attach(h: EditorHandle): () => void {
    this.handle = h
    return () => {
      if (this.handle === h) this.handle = undefined
    }
  }
}
