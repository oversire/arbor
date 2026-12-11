import type { JSX } from 'preact'
import { useServices } from '../../workbench/registry'
import { MarksMenu } from './MarksMenu'

// The row of the marks: the switch, the menu of the kinds and the flow map.
export function MarksBar(): JSX.Element {
  const { map, marks } = useServices()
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
      <button
        type="button"
        class="btn sm mfl"
        title="Open the flow map in a tab: what goes in and out of the code"
        onClick={() => map.openTab('flow')}
      >
        Flow map
      </button>
    </div>
  )
}
