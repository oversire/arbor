import type { CodeSymbol } from './types'

// The symbol with the smallest range that holds the line. The first one wins a tie.
export function symbolAt(symbols: readonly CodeSymbol[], line: number): CodeSymbol | undefined {
  let best: CodeSymbol | undefined
  for (const s of symbols) {
    if (line < s.lines[0] || line > s.lines[1]) continue
    if (!best || s.lines[1] - s.lines[0] < best.lines[1] - best.lines[0]) best = s
  }
  return best
}

// Recv.Name for a method, else Name.
export function displayName(s: { name: string; recv?: string }): string {
  return s.recv ? `${s.recv}.${s.name}` : s.name
}

const LANGS: Record<string, string> = {
  go: 'Go',
  ts: 'TypeScript',
  tsx: 'TypeScript',
  js: 'JavaScript',
  jsx: 'JavaScript',
  swift: 'Swift',
  py: 'Python',
  rs: 'Rust',
}

// The language name of a path, for the message of a repo with no indexer.
export function languageOf(path: string): string {
  const dot = path.lastIndexOf('.')
  return LANGS[dot < 0 ? '' : path.slice(dot + 1).toLowerCase()] ?? 'code'
}

// The name of a symbol without its directory: "events#Retention.Run" gives "Retention.Run".
export function shortId(id: string): string {
  return id.slice(id.indexOf('#') + 1)
}

// The qualifier before a name: the last segment of the part of the id before "#", without its extension, plus ".".
// It gives "" when that segment equals the name, or when the id has no "#".
export function qualifierOf(id: string, name: string): string {
  const at = id.indexOf('#')
  if (at < 0) return ''
  const last = id.slice(0, at).split('/').pop() ?? ''
  const dot = last.lastIndexOf('.')
  const seg = dot > 0 ? last.slice(0, dot) : last
  return seg === '' || seg === '.' || seg === name ? '' : `${seg}.`
}
