import type { JSX } from 'preact'
import { RISKS } from '../../codemap/marks'
import type { Risk, ScanSummary } from '../../codemap/types'

export const RISK_ORDER: readonly Risk[] = ['high', 'medium', 'low', 'gain']

// The pills of the counts of a scan: "▲ 1 high". A zero count has no pill.
export function RiskPills(props: { summary: ScanSummary }): JSX.Element {
  const s = props.summary
  return (
    <>
      {RISK_ORDER.filter((r) => s[r] > 0).map((r) => (
        <span key={r} class={`rpill rk-${r}`}>
          {RISKS[r].glyph} {s[r]} {RISKS[r].word.toLowerCase()}
        </span>
      ))}
    </>
  )
}
