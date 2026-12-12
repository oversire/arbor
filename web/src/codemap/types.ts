// Types and decoders of the codemap schema 2 (codemap/schema/*.json). No component and no fetch here.

export type IndexerInfo = {
  lang: string
  version: number
  catalog?: number
  dialect?: string
  dialect_from?: string
  analyzer?: string
}

export type Fact = {
  kind: string
  value: string
  detail?: string
  line: number
  src: string
  in_loop?: boolean
  conf?: string
  op?: string
  flags?: string[]
  cols?: string[]
}

export type CodeSymbol = {
  id: string
  kind: string
  name: string
  recv?: string
  file: string
  lines: [number, number]
  signature: string
  purpose?: string
  section: string
  exported: boolean
  test?: boolean
  abstract?: boolean
  interface?: boolean
  methods?: string[]
  hash: string
  test_count?: number
  tests?: string[]
  facts?: Fact[]
}

export type Call = {
  from: string
  to: string
  line: number
  count: number
  via: string
  conf?: string
}

export type FileEntry = {
  path: string
  lang: string
  lines: number
  bytes: number
  hash: string
  section: string
  generated?: boolean
}

export type Section = {
  id: string
  parent: string
  name: string
  kind?: string
  files: number
  lines: number
  symbols: number
}

export type ShowSection = Section & { changed: number }

export type SymbolChange = { kind: 'added' | 'modified' | 'removed'; added: number; removed: number }

// Output of `map show`.
export type Show = {
  schema: 2
  worktree: string
  kind: 'commit' | 'worktree'
  commit: string
  base: string
  dirty: boolean
  lens: 'folder' | 'area'
  indexers: IndexerInfo[]
  sections: ShowSection[]
  symbols?: CodeSymbol[]
}

export type Focus = { kind: 'symbol' | 'file' | 'section' | 'entries'; id: string }

export type OutlineRow = {
  id: string
  depth: number
  name: string
  kind: string
  file: string
  line: number
  purpose?: string
  section: string
  test: boolean
  test_count: number
  facts?: Fact[]
  children: number
  outside: boolean
  cycle: boolean
  via?: string
  change?: SymbolChange
  // The own marks, compared with the base.
  marks?: Mark[]
  // The mark kinds that the callees reach.
  below?: KindState[]
  // The callers that are not tests: USED BY for a dbt model.
  callers?: number
  changed_below?: boolean
  // The badge of the entry: "POST /orders", "main", "page" or "exposure".
  entry?: string
}

// A mark kind below a row: the count of its marks in head and the strongest state.
export type KindState = { kind: MarkKind; count: number; state: MarkState }

// Output of `map outline`.
export type Outline = {
  schema: 2
  worktree?: string
  focus: Focus
  title: string
  symbol?: CodeSymbol
  symbol_change?: SymbolChange
  called_by?: OutlineRow[]
  rows: OutlineRow[]
  // Only for a symbol focus: the row of the symbol.
  root?: OutlineRow
  entry_paths?: EntryPath[]
  // True while a new index builds and the last one serves.
  stale?: boolean
}

export type EntryPath = { ids: string[]; complete: boolean; entry?: string }

export type ImpactSymbol = {
  id: string
  name: string
  kind: string
  file: string
  line: number
  section: string
  change: SymbolChange['kind']
  added: number
  removed: number
  test_count: number
  untested: boolean
  entry_paths?: EntryPath[]
}

export type ImpactFile = { path: string; status: 'A' | 'M' | 'D'; section: string; symbols: number }

export type ImpactSection = { id: string; name: string; symbols: number; files: number }

// Output of `map impact`.
export type Impact = {
  schema: 2
  worktree?: string
  commit: string
  base: string
  dirty: boolean
  summary: { symbols: number; files: number; sections: number; untested: number }
  symbols: ImpactSymbol[]
  files: ImpactFile[]
  sections: ImpactSection[]
}

// Output of `map index`.
export type IndexResult = {
  worktree: string
  kind: string
  commit: string
  base: string
  path: string
  built: boolean
  files: number
  symbols: number
  calls: number
  errors: number
  took_ms: number
}

export type KnownMarkKind =
  | 'sql'
  | 'file'
  | 'in'
  | 'out'
  | 'exe'
  | 'loop'
  | 'wait'
  | 'conc'
  | 'cpu'
  | 'join'
  | 'scan'
  | 'star'
  | 'sort'
  | 'mat'
// A later front end can add a kind. The decoders accept each string.
export type MarkKind = KnownMarkKind | (string & {})
export type MarkState = 'new' | 'changed' | 'removed' | 'same'

export type Mark = {
  kind: MarkKind
  fact: string
  value: string
  detail?: string
  base?: string
  op?: string
  line: number
  state: MarkState
  reach?: MarkKind[]
}

export type MarkCount = {
  kind: MarkKind
  count: number
  new: number
  changed: number
  removed: number
  state: MarkState
}

export type MarkCell = {
  id: string
  kind: 'section' | 'file'
  name: string
  lines: number
  changed: number
  marks: MarkCount[]
}

export type Resource = {
  key: string
  kind: MarkKind
  name: string
  dir?: string
  ops: string[]
  count: number
  state: MarkState
  files: string[]
  cells: string[]
}

export type FlowNode = {
  id: string
  kind: 'section' | 'symbol'
  name: string
  file?: string
  line?: number
  state: MarkState
  marks: MarkCount[]
}

export type FlowEdge = { from: string; to: string; ops: string[]; state: MarkState }

export type SymbolMarks = {
  id: string
  name: string
  line: number
  change?: SymbolChange['kind']
  marks: Mark[]
}

// Output of `map marks`.
export type Marks = {
  schema: 2
  worktree?: string
  commit: string
  base: string
  dirty: boolean
  focus: Focus
  kinds: MarkCount[]
  cells: MarkCell[]
  resources: Resource[]
  nodes: FlowNode[]
  edges: FlowEdge[]
  symbols: SymbolMarks[]
}

export type Risk = 'high' | 'medium' | 'low' | 'gain'
export type ScanSide = { ref?: string; commit: string; dirty: boolean }
export type ScanVersions = { indexers: IndexerInfo[]; rules: number }
export type ScanSummary = {
  high: number
  medium: number
  low: number
  gain: number
  accepted: number
  shown: number
}
export type LoopSite = { symbol: string; file: string; line: number }

// One finding of `scan`. path goes from the loop owner, or from the symbol, down to the symbol.
export type Finding = {
  id: string
  risk: Risk
  rule: string
  symbol: string
  name: string
  file: string
  line: number
  mark: Mark
  loop?: LoopSite
  path: string[]
  entries: string[]
  entry_count: number
  detail: string
  check: string
  answered?: string
  lowered?: string[]
  also?: string[]
  code_hash: string
  accepted?: boolean
}

// Output of `scan` (codemap/schema/scan.json).
export type ScanReport = {
  schema: 2
  worktree: string
  mode: 'baseline' | 'diff'
  base: ScanSide
  head: ScanSide
  versions: ScanVersions
  summary: ScanSummary
  kinds: MarkCount[]
  findings: Finding[]
}

export type LayoutItem = { id: string; value: number }
export type LayoutInput = { aspect: number; items: LayoutItem[] }
// A normalized rectangle: x and w are fractions of the width, y and h of the height.
export type LayoutRect = { id: string; x: number; y: number; w: number; h: number }

export class DecodeError extends Error {
  readonly path: string

  constructor(path: string, problem: string) {
    super(`${path}: ${problem}`)
    this.name = 'DecodeError'
    this.path = path
  }
}

type Obj = Record<string, unknown>

// Checks the fields of one JSON object. Each check throws a DecodeError with the JSON path.
class Fields {
  private constructor(
    private readonly o: Obj,
    private readonly path: string,
  ) {}

  static of(v: unknown, path: string): Fields {
    if (typeof v !== 'object' || v === null || Array.isArray(v))
      throw new DecodeError(path, 'must be an object')
    return new Fields(v as Obj, path)
  }

  private at(key: string): string {
    return `${this.path}.${key}`
  }

  private check(key: string, type: 'string' | 'number' | 'boolean', required: boolean): void {
    const v = this.o[key]
    if (v === undefined) {
      if (required) throw new DecodeError(this.at(key), 'is required')
      return
    }
    if (typeof v !== type || (type === 'number' && !Number.isFinite(v))) {
      throw new DecodeError(this.at(key), `must be a ${type}`)
    }
  }

  str(...keys: string[]): this {
    for (const k of keys) this.check(k, 'string', true)
    return this
  }

  num(...keys: string[]): this {
    for (const k of keys) this.check(k, 'number', true)
    return this
  }

  bool(...keys: string[]): this {
    for (const k of keys) this.check(k, 'boolean', true)
    return this
  }

  opt(type: 'string' | 'number' | 'boolean', ...keys: string[]): this {
    for (const k of keys) this.check(k, type, false)
    return this
  }

  schema(): this {
    if (this.o.schema !== 2)
      throw new DecodeError(this.at('schema'), `must be 2, not ${String(this.o.schema)}`)
    return this
  }

  oneOf(key: string, values: readonly string[]): this {
    const v = this.o[key]
    if (typeof v !== 'string' || !values.includes(v)) {
      throw new DecodeError(this.at(key), `must be one of ${values.join(', ')}`)
    }
    return this
  }

  list(key: string, each?: (v: unknown, path: string) => void, required = true): this {
    const v = this.o[key]
    if (v === undefined && !required) return this
    if (!Array.isArray(v)) throw new DecodeError(this.at(key), 'must be an array')
    if (each) for (const [i, x] of v.entries()) each(x, `${this.at(key)}[${i}]`)
    return this
  }

  object(key: string, each: (v: unknown, path: string) => void, required = true): this {
    const v = this.o[key]
    if (v === undefined && !required) return this
    each(v, this.at(key))
    return this
  }

  pair(key: string): this {
    const v = this.o[key]
    if (!Array.isArray(v) || v.length !== 2 || !v.every((n) => typeof n === 'number')) {
      throw new DecodeError(this.at(key), 'must be two numbers')
    }
    return this
  }
}

const CHANGE_KINDS = ['added', 'modified', 'removed'] as const
const MARK_STATES = ['new', 'changed', 'removed', 'same'] as const

function fact(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('kind', 'value', 'src')
    .num('line')
    .opt('string', 'detail', 'conf', 'op')
    .opt('boolean', 'in_loop')
    .list('flags', undefined, false)
    .list('cols', undefined, false)
}

function symbol(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'kind', 'name', 'file', 'signature', 'section', 'hash')
    .pair('lines')
    .bool('exported')
    .opt('string', 'recv', 'purpose')
    .opt('boolean', 'test', 'abstract', 'interface')
    .opt('number', 'test_count')
    .list('methods', undefined, false)
    .list('tests', undefined, false)
    .list('facts', fact, false)
}

function symbolChange(v: unknown, path: string): void {
  Fields.of(v, path).oneOf('kind', CHANGE_KINDS).num('added', 'removed')
}

function showSection(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'parent', 'name')
    .num('files', 'lines', 'symbols', 'changed')
    .opt('string', 'kind')
}

function row(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'name', 'kind', 'file', 'section')
    .num('depth', 'line', 'test_count', 'children')
    .bool('test', 'outside', 'cycle')
    .opt('string', 'purpose', 'via')
    .list('facts', fact, false)
    .object('change', symbolChange, false)
    .list('marks', mark, false)
    .list('below', kindState, false)
    .opt('number', 'callers')
    .opt('boolean', 'changed_below')
    .opt('string', 'entry')
}

function kindState(v: unknown, path: string): void {
  Fields.of(v, path).str('kind').num('count').oneOf('state', MARK_STATES)
}

function entryPath(v: unknown, path: string): void {
  Fields.of(v, path).list('ids').bool('complete').opt('string', 'entry')
}

function impactSymbol(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'name', 'kind', 'file', 'section')
    .num('line', 'added', 'removed', 'test_count')
    .bool('untested')
    .oneOf('change', CHANGE_KINDS)
    .list('entry_paths', entryPath, false)
}

function impactFile(v: unknown, path: string): void {
  Fields.of(v, path).str('path', 'section').num('symbols').oneOf('status', ['A', 'M', 'D'])
}

function impactSection(v: unknown, path: string): void {
  Fields.of(v, path).str('id', 'name').num('symbols', 'files')
}

function focus(v: unknown, path: string): void {
  Fields.of(v, path).str('id').oneOf('kind', ['symbol', 'file', 'section', 'entries'])
}

function indexer(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('lang')
    .num('version')
    .opt('number', 'catalog')
    .opt('string', 'dialect', 'dialect_from', 'analyzer')
}

// The decoders check schema 2 and the required fields. They accept unknown fields.
export function decodeShow(x: unknown): Show {
  Fields.of(x, '$')
    .schema()
    .str('worktree', 'commit', 'base')
    .bool('dirty')
    .oneOf('kind', ['commit', 'worktree'])
    .oneOf('lens', ['folder', 'area'])
    .list('indexers', indexer)
    .list('sections', showSection)
    .list('symbols', symbol, false)
  return x as Show
}

export function decodeOutline(x: unknown): Outline {
  Fields.of(x, '$')
    .schema()
    .str('title')
    .object('focus', focus)
    .object('symbol', symbol, false)
    .object('symbol_change', symbolChange, false)
    .list('called_by', row, false)
    .list('rows', row)
    .object('root', row, false)
    .list('entry_paths', entryPath, false)
    .opt('boolean', 'stale')
  return x as Outline
}

function markCount(v: unknown, path: string): void {
  Fields.of(v, path).str('kind').num('count', 'new', 'changed', 'removed').oneOf('state', MARK_STATES)
}

function mark(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('kind')
    .str('fact', 'value')
    .num('line')
    .oneOf('state', MARK_STATES)
    .opt('string', 'detail', 'base', 'op')
    .list('reach', undefined, false)
}

function markCell(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'name')
    .oneOf('kind', ['section', 'file'])
    .num('lines', 'changed')
    .list('marks', markCount)
}

function resource(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('key', 'name')
    .str('kind')
    .opt('string', 'dir')
    .num('count')
    .oneOf('state', MARK_STATES)
    .list('ops')
    .list('files')
    .list('cells')
}

function flowNode(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'name')
    .oneOf('kind', ['section', 'symbol'])
    .opt('string', 'file')
    .opt('number', 'line')
    .oneOf('state', MARK_STATES)
    .list('marks', markCount)
}

function flowEdge(v: unknown, path: string): void {
  Fields.of(v, path).str('from', 'to').list('ops').oneOf('state', MARK_STATES)
}

function symbolMarks(v: unknown, path: string): void {
  const f = Fields.of(v, path).str('id', 'name').num('line').list('marks', mark)
  if ((v as Obj).change !== undefined) f.oneOf('change', CHANGE_KINDS)
}

export function decodeImpact(x: unknown): Impact {
  Fields.of(x, '$')
    .schema()
    .str('commit', 'base')
    .bool('dirty')
    .object('summary', (v, p) => {
      Fields.of(v, p).num('symbols', 'files', 'sections', 'untested')
    })
    .list('symbols', impactSymbol)
    .list('files', impactFile)
    .list('sections', impactSection)
  return x as Impact
}

export function decodeMarks(x: unknown): Marks {
  Fields.of(x, '$')
    .schema()
    .str('commit', 'base')
    .opt('string', 'worktree')
    .bool('dirty')
    .object('focus', focus)
    .list('kinds', markCount)
    .list('cells', markCell)
    .list('resources', resource)
    .list('nodes', flowNode)
    .list('edges', flowEdge)
    .list('symbols', symbolMarks)
  return x as Marks
}

const RISK_VALUES = ['high', 'medium', 'low', 'gain'] as const

function scanSide(v: unknown, path: string): void {
  Fields.of(v, path).str('commit').bool('dirty').opt('string', 'ref')
}

function finding(v: unknown, path: string): void {
  Fields.of(v, path)
    .str('id', 'rule', 'symbol', 'name', 'file', 'detail', 'check', 'code_hash')
    .oneOf('risk', RISK_VALUES)
    .num('line', 'entry_count')
    .object('mark', mark)
    .object(
      'loop',
      (l, p) => {
        Fields.of(l, p).str('symbol', 'file').num('line')
      },
      false,
    )
    .list('path')
    .list('entries')
    .opt('string', 'answered')
    .list('lowered', undefined, false)
    .list('also', undefined, false)
    .opt('boolean', 'accepted')
}

export function decodeScanReport(x: unknown): ScanReport {
  Fields.of(x, '$')
    .schema()
    .str('worktree')
    .oneOf('mode', ['baseline', 'diff'])
    .object('base', scanSide)
    .object('head', scanSide)
    .object('versions', (v, p) => {
      Fields.of(v, p).list('indexers', indexer).num('rules')
    })
    .object('summary', (v, p) => {
      Fields.of(v, p).num('high', 'medium', 'low', 'gain', 'accepted', 'shown')
    })
    .list('kinds', markCount)
    .list('findings', finding)
  return x as ScanReport
}
