import type { JSX } from 'preact'
import type { ExNode } from './explorerModel'

export type IconKind =
  | 'folder'
  | 'folder-open'
  | 'file'
  | 'code'
  | 'config'
  | 'data'
  | 'doc'
  | 'lock'
  | 'repo'
  | 'group'
  | 'worktree'
  | 'branch'
  | 'symlink'

type Shape = {
  d: readonly string[]
  circles?: readonly (readonly [number, number, number])[]
  rects?: readonly (readonly [number, number, number, number, number])[]
}

const CODE = new Set([
  'go',
  'ts',
  'tsx',
  'mts',
  'cts',
  'js',
  'jsx',
  'mjs',
  'cjs',
  'py',
  'swift',
  'rs',
  'rb',
  'java',
  'kt',
  'kts',
  'c',
  'h',
  'cc',
  'cpp',
  'hpp',
  'cs',
  'php',
  'sh',
  'bash',
  'zsh',
  'fish',
  'html',
  'css',
  'scss',
])
const CONFIG = new Set(['toml', 'json', 'yaml', 'yml', 'ini', 'conf', 'cfg', 'properties'])
const DATA = new Set(['db', 'sqlite', 'sqlite3', 'csv', 'tsv', 'parquet', 'sql'])
const DOC = new Set(['md', 'markdown', 'txt', 'rst'])

// The type of a file comes from its extension. The shape of the icon shows the type.
export function fileIcon(name: string): IconKind {
  const dot = name.lastIndexOf('.')
  const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : ''
  if (ext === 'lock') return 'lock'
  if (CONFIG.has(ext)) return 'config'
  if (DATA.has(ext)) return 'data'
  if (DOC.has(ext)) return 'doc'
  if (CODE.has(ext)) return 'code'
  return 'file'
}

export function iconKindOf(node: ExNode, open = false): IconKind {
  switch (node.kind) {
    case 'dir':
      return open ? 'folder-open' : 'folder'
    case 'file':
      return fileIcon(node.name)
    case 'repo':
    case 'group':
    case 'worktree':
    case 'branch':
    case 'symlink':
      return node.kind
  }
}

const SHAPES: Record<IconKind, Shape> = {
  folder: {
    d: [
      'M1.9 4.3c0-.6.5-1.1 1.1-1.1h3l1.4 1.5h5.6c.6 0 1.1.5 1.1 1.1v6.4c0 .6-.5 1.1-1.1 1.1H3c-.6 0-1.1-.5-1.1-1.1z',
    ],
  },
  'folder-open': {
    d: [
      'M1.9 11.9V4.3c0-.6.5-1.1 1.1-1.1h3l1.4 1.5h5c.6 0 1.1.5 1.1 1.1v1',
      'M2.1 12.3l1.5-4.8c.1-.4.5-.6.9-.6h9.3c.6 0 1 .5.9 1.1l-1.3 4.3z',
    ],
  },
  file: {
    d: ['M3.5 2.4h5.7l3.1 3.1v8.1h-8.8z', 'M9.1 2.4v3.2h3.1'],
  },
  code: {
    d: [
      'M3.5 2.4h5.7l3.1 3.1v8.1h-8.8z',
      'M9.1 2.4v3.2h3.1',
      'M6.4 7.9L4.9 9.4l1.5 1.6 M9.6 7.9l1.5 1.5-1.5 1.6 M8.5 7.7l-1 3.6',
    ],
  },
  config: {
    d: [
      'M3.5 2.4h5.7l3.1 3.1v8.1h-8.8z',
      'M9.1 2.4v3.2h3.1',
      'M5.4 8.1h5.2 M5.4 10.7h5.2 M7 7.3v1.6 M9.8 9.9v1.6',
    ],
  },
  data: {
    d: [
      'M3.3 4.4c0-1.1 2.1-2 4.7-2s4.7.9 4.7 2v7.2c0 1.1-2.1 2-4.7 2s-4.7-.9-4.7-2z',
      'M3.3 4.4c0 1.1 2.1 2 4.7 2s4.7-.9 4.7-2 M3.3 8c0 1.1 2.1 2 4.7 2s4.7-.9 4.7-2',
    ],
  },
  doc: {
    d: ['M3.5 2.4h5.7l3.1 3.1v8.1h-8.8z', 'M9.1 2.4v3.2h3.1', 'M5.5 8h5 M5.5 10.2h3.5'],
  },
  lock: {
    d: ['M5.4 7V5.3a2.6 2.6 0 015.2 0V7', 'M8 9.4v2'],
    rects: [[3.2, 7, 9.6, 6.8, 1.5]],
  },
  repo: {
    d: [
      'M3.2 3.2c0-.7.6-1.2 1.2-1.2h7.2c.6 0 1.1.5 1.1 1.1v9.5H4.4c-.7 0-1.2-.5-1.2-1.2z',
      'M3.2 11.1c0-.8.6-1.4 1.4-1.4h8.1 M6 4.4h4.1 M6 6.4h2.8',
    ],
  },
  group: {
    d: ['M8 2.4l5.7 2.8L8 8 2.3 5.2z', 'M2.6 8L8 10.7 13.4 8 M2.6 10.6L8 13.3l5.4-2.7'],
  },
  worktree: {
    d: ['M5.4 13.6h6.9c.8 0 1.5-.7 1.5-1.5V5.2'],
    rects: [[2.2, 2.4, 8.4, 8.4, 1.5]],
  },
  branch: {
    d: ['M4.6 5v6 M11.4 7.7v.6c0 1.6-1.3 2.9-2.9 2.9H6'],
    circles: [
      [4.6, 3.6, 1.4],
      [4.6, 12.4, 1.4],
      [11.4, 6.3, 1.4],
    ],
  },
  symlink: {
    d: ['M6.6 9.4l2.8-2.8 M5.3 8.2l-1 .9a2.1 2.1 0 003 3l.9-1 M10.7 7.8l1-.9a2.1 2.1 0 00-3-3l-.9 1'],
  },
}

export function ExplorerIcon(props: { node: ExNode; open?: boolean }): JSX.Element {
  const kind = iconKindOf(props.node, props.open)
  const shape = SHAPES[kind]
  return (
    <span class="ri" data-kind={kind} aria-hidden="true">
      <svg viewBox="0 0 16 16" aria-hidden="true">
        {shape.rects?.map(([x, y, width, height, rx]) => (
          <rect key={`${x}-${y}`} x={x} y={y} width={width} height={height} rx={rx} />
        ))}
        {shape.circles?.map(([cx, cy, r]) => (
          <circle key={`${cx}-${cy}`} cx={cx} cy={cy} r={r} />
        ))}
        {shape.d.map((d) => (
          <path key={d} d={d} />
        ))}
      </svg>
    </span>
  )
}
