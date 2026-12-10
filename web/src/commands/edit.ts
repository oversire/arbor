import type { Store } from '../state/store'
import type { Command, Services } from '../workbench/registry'

// The commands of the edit mode. They act on the open code editor.
export function editCommands(sv: Services): Command[] {
  const { edit, active } = sv
  const session = (s: Store) => {
    const id = s.active.value
    return id === undefined ? undefined : edit.edits.value.get(id)
  }
  return [
    {
      id: 'file.edit',
      title: 'Edit this file',
      when: (s) => !session(s) && edit.canEdit(s.activeTab.value).ok,
      run: () => active.get()?.edit?.(),
    },
    {
      id: 'file.save',
      title: 'Save',
      keys: 'Mod+S',
      op: 'file write',
      when: (s) => session(s)?.status === 'editing',
      run: () => active.get()?.save?.(),
    },
    {
      id: 'file.cancel',
      title: 'Cancel the edit',
      when: (s) => session(s) !== undefined,
      run: () => active.get()?.cancel?.(),
    },
  ]
}
