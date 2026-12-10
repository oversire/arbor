import type { JSX } from 'preact'
import { useEffect, useRef } from 'preact/hooks'
import { useServices } from '../workbench/registry'

export function PromptPanel(): JSX.Element {
  const { notes } = useServices()
  const pre = useRef<HTMLPreElement>(null)
  const text = notes.promptText.value
  const message = notes.copyMessage.value
  // Read the notes and the scope, so the prompt loads again when they change.
  const shown = notes.current.value
  const scope = notes.scope.value

  useEffect(() => {
    void notes.refreshPrompt()
  }, [notes, shown, scope])

  // A blocked copy opens this tab. Select the text, so the user can copy it by hand.
  useEffect(() => {
    if (message.startsWith('Copy is blocked') && pre.current && text) {
      window.getSelection()?.selectAllChildren(pre.current)
    }
  }, [message, text])

  return (
    <div class="notes">
      <div class="notes-bar">
        <h3 class="notes-count">Prompt</h3>
        <span class="sp" />
        <span class="notes-msg" role="status">
          {message}
        </span>
        <button
          type="button"
          class="btn sm pri"
          disabled={shown.length === 0}
          onClick={() => void notes.copyPrompt()}
        >
          Copy
        </button>
      </div>
      <pre class="pv" ref={pre}>
        {shown.length === 0 ? 'There are no notes yet. The prompt is empty.' : text}
      </pre>
    </div>
  )
}
