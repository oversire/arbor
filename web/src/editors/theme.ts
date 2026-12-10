import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import type { Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { tags as t } from '@lezer/highlight'

// Okabe-Ito hues. The light value is darker than the dark value, for contrast. Shape also tells the token kind:
// keywords are bold, comments are italic, strings and numbers differ in color.
const pair = (light: string, dark: string) => `light-dark(${light}, ${dark})`
const KEYWORD = pair('#9b2e6e', '#e49bc4')
const STRING = pair('#005f8f', '#56b4e9')
const NUMBER = pair('#a84700', '#f0a050')
const FUNCTION = pair('#8a5d00', '#e69f00')
const TYPE = pair('#00694d', '#2fd1a5')
const ADD_TINT = pair('#e2f4ec', '#0d2e24')
const DEL_TINT = pair('#fbe8df', '#3a1e12')
const ADD_INK = pair('#007a5a', '#009e73')
const DEL_INK = pair('#b84a00', '#d55e00')
const ACTIVE_LINE = pair('#e6ecfa', '#1a2a5a')

export const arborHighlight = HighlightStyle.define([
  {
    tag: [t.keyword, t.controlKeyword, t.moduleKeyword, t.operatorKeyword],
    color: KEYWORD,
    fontWeight: '600',
  },
  { tag: [t.definitionKeyword, t.modifier], color: KEYWORD, fontWeight: '600' },
  { tag: [t.string, t.special(t.string), t.regexp], color: STRING },
  { tag: [t.number, t.bool, t.null, t.atom], color: NUMBER },
  {
    tag: [t.lineComment, t.blockComment, t.docComment, t.comment],
    color: 'var(--mute)',
    fontStyle: 'italic',
  },
  {
    tag: [t.function(t.variableName), t.function(t.propertyName), t.definition(t.function(t.variableName))],
    color: FUNCTION,
  },
  { tag: [t.typeName, t.className, t.namespace], color: TYPE },
  { tag: [t.propertyName, t.attributeName], color: 'var(--ink)' },
  { tag: [t.heading], fontWeight: '700', color: KEYWORD },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: t.strong, fontWeight: '700' },
  { tag: t.link, textDecoration: 'underline', color: STRING },
  { tag: t.invalid, textDecoration: 'underline wavy', color: DEL_INK },
])

const base = EditorView.theme({
  '&': { color: 'var(--ink)', backgroundColor: 'var(--panel)', fontSize: '13px', height: '100%' },
  '&.cm-focused': { outline: '3px solid var(--blu)', outlineOffset: '-3px' },
  '.cm-scroller': { fontFamily: 'var(--mono)', lineHeight: '1.6', tabSize: '4' },
  '.cm-content': { caretColor: 'var(--ink)' },
  '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--ink)' },
  '.cm-gutters': { backgroundColor: 'var(--panel)', color: 'var(--mute)', border: 'none' },
  '.cm-lineNumbers .cm-gutterElement': { padding: '0 6px 0 8px' },
  '.cm-activeLine': { backgroundColor: ACTIVE_LINE },
  '.cm-activeLineGutter': { backgroundColor: ACTIVE_LINE, color: 'var(--ink)', fontWeight: '500' },
  '.cm-foldPlaceholder': {
    backgroundColor: 'var(--soft)',
    border: '1px solid var(--line)',
    color: 'var(--mute)',
  },
  '.cm-searchMatch': { backgroundColor: pair('#fde68a', '#6b5200'), outline: '1px solid var(--org)' },
  '.cm-searchMatch.cm-searchMatch-selected': { backgroundColor: pair('#fcd34d', '#8a6a00') },
  '.cm-panels': { backgroundColor: 'var(--soft)', color: 'var(--ink)', borderColor: 'var(--line)' },
  '.cm-panels input, .cm-panels button': { font: 'inherit', fontSize: '12.5px' },
  '.cm-panels input': {
    backgroundColor: 'var(--panel)',
    color: 'var(--ink)',
    border: '1px solid var(--line)',
  },
  '.cm-panels button': {
    backgroundColor: 'var(--panel)',
    color: 'var(--ink)',
    border: '1px solid var(--line)',
    backgroundImage: 'none',
  },
})

// The change marks are text, not only color: "+" for a new line, "-" for an old line, "~" for a line with changed words.
// The mark sits in the left padding of the line.
const MARK_PAD = '2.4ch'
const marks = EditorView.theme({
  '&': { height: 'auto' },
  '.cm-scroller': { overflow: 'visible' },
  '.cm-line': { position: 'relative', paddingLeft: `calc(6px + ${MARK_PAD})` },
  '.cm-changedLine::before, .cm-inlineChangedLine::before, .cm-deletedChunk .cm-deletedLine::before': {
    position: 'absolute',
    left: '0.6ch',
    fontWeight: '700',
  },
  '&.cm-merge-b .cm-changedLine': { backgroundColor: ADD_TINT },
  '&.cm-merge-b .cm-changedLine::before': { content: '"+"', color: ADD_INK },
  '&.cm-merge-b .cm-inlineChangedLine': { backgroundColor: ADD_TINT },
  '.cm-inlineChangedLine::before': { content: '"~"', color: ADD_INK },
  '&.cm-merge-a .cm-changedLine': { backgroundColor: DEL_TINT },
  '&.cm-merge-a .cm-changedLine::before': { content: '"-"', color: DEL_INK },
  '.cm-deletedChunk': { backgroundColor: DEL_TINT, padding: `0 0 0 calc(6px + ${MARK_PAD})` },
  '.cm-deletedChunk .cm-deletedLine': { position: 'relative', paddingLeft: '0' },
  '.cm-deletedChunk .cm-deletedLine::before': {
    content: '"-"',
    color: DEL_INK,
    left: `calc(-${MARK_PAD} + 0.6ch)`,
  },
  '.cm-changeGutter': { width: '3px', paddingLeft: '0' },
  '&.cm-merge-b .cm-changedLineGutter': { backgroundColor: ADD_INK },
  '&.cm-merge-a .cm-changedLineGutter, .cm-deletedLineGutter': { backgroundColor: DEL_INK },
  // The +, - and ~ line marks are the signal that is not color, so the changed text gets only a stronger tint.
  '.cm-changedText': { backgroundImage: 'none !important' },
  '&.cm-merge-b .cm-changedText': { backgroundColor: pair('#c6ecdb', '#14513e') },
  '&.cm-merge-a .cm-changedText, .cm-deletedChunk .cm-deletedText': {
    backgroundColor: pair('#f8d7c4', '#6b3517'),
  },
  '.cm-collapsedLines': {
    color: 'var(--mute)',
    background: 'var(--soft)',
    borderTop: '1px solid var(--line)',
    borderBottom: '1px solid var(--line)',
  },
})

export const arborTheme: Extension = [base, syntaxHighlighting(arborHighlight)]
export const diffTheme: Extension = marks

// The page follows the color scheme of the system. CodeMirror needs to know it for its own defaults.
export function schemeExtension(): Extension {
  return EditorView.darkTheme.of(window.matchMedia('(prefers-color-scheme: dark)').matches)
}
