import type { JSX } from 'preact'
import { useEffect, useRef } from 'preact/hooks'
import { formatKeys } from '../commands/commands'
import { useServices } from './registry'

const MAC = /Mac|iPhone|iPad/.test(navigator.platform)

// The command palette (Mod+K) and the quick open (Mod+P).
export function Palette(): JSX.Element | null {
  const { palette } = useServices()
  const input = useRef<HTMLInputElement>(null)
  const open = palette.open.value
  useEffect(() => {
    if (!open) return
    const before = document.activeElement as HTMLElement | null
    input.current?.focus()
    return () => before?.focus()
  }, [open])
  if (!open) return null

  const items = palette.items.value
  const at = Math.min(palette.index.value, items.length - 1)
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === 'Escape') palette.hide()
    else if (e.key === 'Enter') void palette.runSelected()
    else if (e.key === 'ArrowDown') palette.move(1)
    else if (e.key === 'ArrowUp') palette.move(-1)
    else return
    e.preventDefault()
    e.stopPropagation()
  }
  return (
    <div class="pal">
      <button type="button" class="pal-bg" tabIndex={-1} aria-label="Close" onClick={() => palette.hide()} />
      <div class="palb" role="dialog" aria-modal="true" aria-label="Commands and files">
        <input
          ref={input}
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="pal-list"
          aria-activedescendant={at >= 0 ? `pal-${at}` : undefined}
          aria-label="Type a command or a file name"
          placeholder="Type a command, or a file name. Start with > for commands only."
          autoComplete="off"
          value={palette.query.value}
          onInput={(e) => palette.setQuery(e.currentTarget.value)}
          onKeyDown={onKeyDown}
        />
        <div class="pl" id="pal-list" role="listbox" aria-label="Results">
          {items.map((it, i) => (
            <div
              key={it.id}
              id={`pal-${i}`}
              class={i === at ? 'pi on' : 'pi'}
              role="option"
              aria-selected={i === at}
              tabIndex={-1}
              onClick={() => void palette.run(it)}
              onKeyDown={() => undefined}
            >
              <span class="lbl">{it.label}</span>
              <span class="hint">
                {it.keys && <kbd>{formatKeys(it.keys, MAC)}</kbd>}
                <code>{it.hint}</code>
              </span>
            </div>
          ))}
          {items.length === 0 && <p class="empty">No match.</p>}
        </div>
      </div>
    </div>
  )
}
