import type { Command, Services } from '../workbench/registry'

export function cleanCommands(sv: Services): Command[] {
  const { clean } = sv
  return [{ id: 'clean.plan', title: 'Plan the clean-up', op: 'clean plan', run: () => clean.open() }]
}
