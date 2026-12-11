import type { JSX } from 'preact'
import type { View } from '../../workbench/registry'
import { CodeMap } from './CodeMap'
import { CodeMapActions } from './CodeMapActions'

export function CodeMapPanel(): JSX.Element {
  return <CodeMap />
}

export const codeMapView: View = {
  id: 'codemap',
  place: 'right',
  title: 'Code map',
  component: CodeMapPanel,
  actions: CodeMapActions,
}
