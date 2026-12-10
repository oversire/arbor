import { Fragment, type JSX } from 'preact'
import { shortId } from '../../codemap/symbols'
import type { Impact, ImpactSymbol, OutlineRow } from '../../codemap/types'
import { MapRow } from './MapRow'

// An impact symbol as a row of the tree. The symbols of an impact have no callees in the list.
function asRow(s: ImpactSymbol): OutlineRow {
  return {
    id: s.id,
    depth: 0,
    name: s.name,
    kind: s.kind,
    file: s.file,
    line: s.line,
    section: s.section,
    test: false,
    test_count: s.test_count,
    children: 0,
    outside: false,
    cycle: false,
    change: { kind: s.change, added: s.added, removed: s.removed },
  }
}

export function ImpactBody(props: { impact: Impact; main?: boolean }): JSX.Element {
  const { impact, main = false } = props
  if (impact.symbols.length === 0) {
    return (
      <p class="empty">
        {main ? 'A main checkout has no change against its base.' : 'No indexed function changed here.'}
      </p>
    )
  }
  const names = new Map(impact.sections.map((s) => [s.id, s.name]))
  const sections = [...new Set(impact.symbols.map((s) => names.get(s.section) ?? s.section))]
  const n = impact.symbols.length
  return (
    <>
      <p class="msum">
        {n} {n === 1 ? 'function' : 'functions'} changed in {sections.join(', ')}.
      </p>
      <div role="tree" aria-label="Changed functions">
        {impact.symbols.map((s) => (
          <Fragment key={s.id}>
            <MapRow row={asRow(s)} path={`change:${s.id}`} lead="•" level={0} />
            {(s.entry_paths ?? []).map((p) => (
              <div key={p.ids.join('>')} class="epath">
                Entry:{' '}
                {p.ids.map((id, i) => (
                  <Fragment key={id}>
                    {i > 0 && ' › '}
                    <code>{shortId(id)}</code>
                  </Fragment>
                ))}
                {!p.complete && ' …'}
              </div>
            ))}
          </Fragment>
        ))}
      </div>
    </>
  )
}
