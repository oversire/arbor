import type { Impact, IndexResult, Marks, Outline, ScanReport, Show } from '../codemap/types'
import type { OpName } from './ops.gen'

// Output types of the ops. They follow the JSON tags of the Go structs.

export type ArgInfo = {
  name: string
  type: string
  required: boolean
  positional: boolean
  help?: string
  default?: string
  enum?: string[]
}

export type OpInfo = {
  name: string
  summary: string
  kind: 'read' | 'write' | 'destroy'
  scope: 'hub' | 'workspace'
  method: 'GET' | 'POST'
  path: string
  usage: string
  args: ArgInfo[]
}

export type Catalog = { version: string; root: string; ops: OpInfo[] }

export type ArborEvent = { kind: string; worktree?: string; path?: string; time: string }

export type Repo = {
  id: string
  name: string
  path: string
  common_dir: string
  base: string
  inside: boolean
  worktrees: number
}

export type Base = { ref: string; commit: string; merge_base: string }

export type Status = {
  branch: string
  head: string
  upstream: string
  detached: boolean
  dirty: boolean
  ahead: number
  behind: number
  ahead_of_base: number
  behind_base: number
  staged: number
  unstaged: number
  untracked: number
  conflicted: number
  changed: number
  base: Base
}

export type Worktree = {
  id: string
  repo: string
  name: string
  path: string
  branch: string
  head: string
  group: string
  nested_in: string
  lock_reason: string
  main: boolean
  detached: boolean
  locked: boolean
  prunable: boolean
  gone: boolean
  inside: boolean
  status?: Status
}

export type Group = { id: string; name: string; path: string; branch: string; worktrees: string[] }

// Output of `worktree ls`.
export type Snapshot = {
  root: string
  root_kind: 'repo' | 'folder'
  scanned_at: string
  repos: Repo[]
  groups: Group[]
  worktrees: Worktree[]
}

export type Branch = {
  repo: string
  name: string
  head: string
  upstream: string
  worktree: string
  subject: string
  remote: boolean
  ahead: number
  behind: number
  committed_at: string
}

export type TreeEntry = {
  name: string
  path: string
  kind: 'file' | 'dir' | 'symlink' | 'repo' | 'worktree' | 'submodule'
  status: string
  worktree: string
  changed: number
  ignored: boolean
}

// Output of `tree`. worktree is "" for a folder that is not in a checkout.
export type Tree = { worktree: string; path: string; ref: string; base: string; entries: TreeEntry[] }

// Output of `file read`.
export type FileText = {
  worktree: string
  path: string
  ref: string
  revision: string
  mode: string
  size: number
  binary: boolean
  too_large: boolean
  read_only: boolean
  text: string
}

// Output of `file ls`.
export type FileList = { worktree: string; ref: string; files: string[]; truncated: boolean }

export type DiffLine = { kind: string; old: number; new: number; text: string }

export type Hunk = {
  id: string
  section: string
  old_start: number
  old_lines: number
  new_start: number
  new_lines: number
  lines: DiffLine[]
  no_newline_old: boolean
  no_newline_new: boolean
}

export type FileDiff = {
  path: string
  old_path: string
  status: string
  old_mode: string
  new_mode: string
  binary: boolean
  generated: boolean
  truncated: boolean
  additions: number
  deletions: number
  hunks: Hunk[]
}

export type Commit = { sha: string; subject: string; author: string; time: string }

export type CommitDetail = {
  sha: string
  parents: string[]
  author: string
  author_email: string
  authored_at: string
  committer: string
  committed_at: string
  subject: string
  body: string
  refs: string[]
}

export type CommitShow = CommitDetail & {
  worktree: string
  files: FileDiff[]
  stats: { files: number; additions: number; deletions: number }
}

// Output of `diff`.
export type Diff = {
  worktree: string
  ref: string
  mode: string
  from: string
  to: string
  base: Base
  head: string
  files: FileDiff[]
  stats: { files: number; additions: number; deletions: number }
  commits: Commit[]
}

export type ChangesRepo = {
  worktree: string
  repo: string
  name: string
  path: string
  branch: string
  head: string
  detached: boolean
  main: boolean
  base: Base
  note: string
  ahead: number
  behind: number
  dirty: boolean
  stats: { files: number; additions: number; deletions: number }
  files: FileDiff[]
  error: string
}

export type ChangesPart = {
  id: string
  name: string
  key: string
  path: string
  group: boolean
  stats: { files: number; additions: number; deletions: number }
  repos: ChangesRepo[]
}

export type Changes = {
  folder: string
  base: string
  parts: ChangesPart[]
  missing: string[]
  stats: { files: number; additions: number; deletions: number }
}

export type BranchList = { branches: Branch[] }

export type WorkspaceRow = {
  root: string
  repos: number
  worktrees: number
  worker: 'stopped' | 'starting' | 'running' | 'indexing' | 'crashed' | 'unknown'
  pid?: number
  pages: number
  last_used_at?: string
}

export type WorkspaceList = { workspaces: WorkspaceRow[] }
export type WorkspaceAdded = { root: string; added: boolean; inside?: string; taken_in: string[] }
export type WorkspaceRemoved = { root: string }

export type RepoList = { root: string; root_kind: 'repo' | 'folder'; repos: Repo[] }

export type NoteKind = 'must' | 'should' | 'question' | 'nit'
export type NoteTarget = 'line' | 'file' | 'symbol' | 'change'

// One review note. current_line, current_end_line and outdated come from the read.
export type Note = {
  id: string
  kind: NoteKind
  text: string
  target: NoteTarget
  path: string
  side: 'new' | 'old' | ''
  line: number
  end_line: number
  code: string
  hash: string
  symbol: string
  commit: string
  created_at: string
  updated_at: string
  current_line: number
  current_end_line: number
  outdated: boolean
}

export type NoteRound = { round: number; closed_at: string; notes: Note[] }

// Output of `note ls`.
export type NoteBook = {
  worktree: string
  worktree_path: string
  branch: string
  revision: string
  round: number
  notes: Note[]
  rounds?: NoteRound[]
}

// Output of `prompt`.
export type Prompt = { scope: 'worktree' | 'group'; worktrees: string[]; notes: number; text: string }

// Output of `file write`.
export type FileWritten = {
  worktree: string
  path: string
  revision: string
  bytes: number
  written_at: string
}

// Output of `config get` and `config set`. A missing serve_tailnet means true.
export type Settings = { edit_main: boolean; serve_tailnet?: boolean; file: string }

// One row of `config ls`.
export type ConfigRow = { key: string; value: string; default: string; description: string }

export type CleanSignal = 'main' | 'locked' | 'gone' | 'merged' | 'no_commits' | 'idle' | 'dirty' | 'unpushed'

// One worktree of the clean-up plan. selected is the default choice of the server.
export type Candidate = {
  worktree: Worktree
  signals: CleanSignal[]
  blocked: boolean
  needs_force: boolean
  reasons: string[]
  ahead: number
  unpushed: number
  dirty_files: number
  last_change: string
  base: string
  selected: boolean
  commands: string[]
}

// Output of `clean plan`.
export type CleanPlan = { generated_at: string; idle_days: number; items: Candidate[] }

export type Removed = {
  path: string
  branch: string
  branch_deleted: boolean
  trash: string
  warnings: string[]
}

// Output of `worktree remove` with a confirm.
export type Removal = { removed: Removed[]; pruned: string[]; group_dirs_removed: string[] }

// Output of `worktree remove` with no confirm: the dry run.
export type RemovePlan = { worktrees: string[]; commands: string[]; trash: string[] }

// Output of `scan`. failed is true when a finding is at or above fail_on. markdown is set for format md.
export type ScanResult = ScanReport & { fail_on?: string; failed: boolean; markdown?: string }

// One accepted finding of `scan accept`.
export type AcceptEntry = {
  id: string
  rule: string
  symbol: string
  code_hash: string
  note?: string
  worktree: string
  accepted_at: string
}

// The output of `resolve`. The Go Target keeps layout, scope and group out of the JSON.
export type Resolved = {
  workspace?: string
  worktree?: string
  folder?: string
  view:
    | 'workspaces'
    | 'folder'
    | 'code'
    | 'blob'
    | 'commit'
    | 'diff'
    | 'compare'
    | 'changes'
    | 'map'
    | 'flow'
    | 'scan'
    | 'clean'
  rev?: string
  commit?: string
  subject?: string
  base?: string
  mode?: string
  file?: string
  line?: number
  end_line?: number
  side?: 'new' | 'old'
  parts?: string[]
  redirect?: string
  url: string
  layout?: 'unified' | 'split'
  scope?: 'folder' | 'worktrees' | 'branches'
  group?: 'part' | 'repo'
}

// The output type of each op. Each later ticket adds its entries.
export interface OpOutputs {
  resolve: Resolved
  ops: Catalog
  'repo ls': RepoList
  'worktree ls': Snapshot
  'branch ls': BranchList
  tree: Tree
  'file ls': FileList
  'file read': FileText
  'file write': FileWritten
  'config get': Settings
  'config ls': ConfigRow[]
  'config set': Settings
  'clean plan': CleanPlan
  'worktree remove': Removal
  diff: Diff
  changes: Changes
  'commit show': CommitShow
  status: Status & { worktree: string }
  'workspace ls': WorkspaceList
  'workspace add': WorkspaceAdded
  'workspace rm': WorkspaceRemoved
  'note ls': NoteBook
  'note add': { revision: string; note: Note }
  'note edit': { revision: string; note: Note }
  'note rm': { revision: string; removed: string }
  'note close': { revision: string; round: number; archived: number }
  prompt: Prompt
  'map show': Show
  'map outline': Outline
  'map impact': Impact
  'map index': IndexResult
  'map marks': Marks
  scan: ScanResult
  'scan accept': { accepted: AcceptEntry[] }
  'scan reopen': { reopened: string[] }
}

export type OpOutput<N extends OpName> = N extends keyof OpOutputs ? OpOutputs[N] : unknown
