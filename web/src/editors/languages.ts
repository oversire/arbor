import { StreamLanguage } from '@codemirror/language'
import type { Extension } from '@codemirror/state'

export type LangId =
  | 'go'
  | 'ts'
  | 'tsx'
  | 'js'
  | 'jsx'
  | 'swift'
  | 'python'
  | 'markdown'
  | 'json'
  | 'yaml'
  | 'sql'
  | 'shell'
  | 'text'

const BY_EXT: Record<string, LangId> = {
  go: 'go',
  ts: 'ts',
  mts: 'ts',
  cts: 'ts',
  tsx: 'tsx',
  js: 'js',
  mjs: 'js',
  cjs: 'js',
  jsx: 'jsx',
  swift: 'swift',
  py: 'python',
  md: 'markdown',
  markdown: 'markdown',
  json: 'json',
  yaml: 'yaml',
  yml: 'yaml',
  sql: 'sql',
  sh: 'shell',
  bash: 'shell',
  zsh: 'shell',
}

export function langOf(path: string): LangId {
  const name = path.slice(path.lastIndexOf('/') + 1)
  const dot = name.lastIndexOf('.')
  return dot < 0 ? 'text' : (BY_EXT[name.slice(dot + 1).toLowerCase()] ?? 'text')
}

// Each language pack loads on first use, so the main chunk stays small.
export async function loadLanguage(id: LangId): Promise<Extension | null> {
  switch (id) {
    case 'go':
      return (await import('@codemirror/lang-go')).go()
    case 'ts':
    case 'tsx':
    case 'js':
    case 'jsx':
      return (await import('@codemirror/lang-javascript')).javascript({
        typescript: id === 'ts' || id === 'tsx',
        jsx: id === 'tsx' || id === 'jsx',
      })
    case 'python':
      return (await import('@codemirror/lang-python')).python()
    case 'markdown':
      return (await import('@codemirror/lang-markdown')).markdown()
    case 'json':
      return (await import('@codemirror/lang-json')).json()
    case 'yaml':
      return (await import('@codemirror/lang-yaml')).yaml()
    case 'sql':
      return (await import('@codemirror/lang-sql')).sql()
    case 'swift': {
      const { swift } = await import('@codemirror/legacy-modes/mode/swift')
      return StreamLanguage.define(swift)
    }
    case 'shell': {
      const { shell } = await import('@codemirror/legacy-modes/mode/shell')
      return StreamLanguage.define(shell)
    }
    default:
      return null
  }
}
