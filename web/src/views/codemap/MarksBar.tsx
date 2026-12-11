import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { MarksMenu } from './MarksMenu'

// The row of the marks: the switch and the menu of the kinds.
export function MarksBar(): JSX.Element {
  const { marks } = useServices()
  return (
    <div class="mbar">
      <label class="mon">
        <input
          type="checkbox"
          checked={marks.on.value}
          onChange={(e) => marks.setOn(e.currentTarget.checked)}
        />
        Marks
      </label>
      <MarksMenu />
    </div>
  )
}
