import type { JSX } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import { addressPath } from '../state/url'
import { shortPath } from '../state/workspaces'
import { useServices } from './registry'
import { menuKeys } from './roving'

// The workspace switcher of the title bar. A choice does a full page navigation.
export function WorkspaceSwitch(): JSX.Element {
  const { workspaces, store } = useServices()
  const root = store.root.value?.path ?? ''
  const home = store.home.value
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    void workspaces.load()
  }, [workspaces])
  useEffect(() => {
    if (!open) return
    box.current?.querySelector<HTMLElement>('[role=menuitem]')?.focus()
    const onDown = (e: PointerEvent) => {
      if (e.target instanceof Node && !box.current?.contains(e.target)) setOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    return () => document.removeEventListener('pointerdown', onDown)
  }, [open])

  const state = workspaces.list.value
  const rows = state.state === 'ready' ? state.value : []
  const go = (path: string) => {
    setOpen(false)
    window.location.assign(path)
  }
  const onMenuKey = (e: KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      setOpen(false)
      button.current?.focus()
      return
    }
    menuKeys(e)
  }
  return (
    <div class="wsswitch" ref={box}>
      <button
        ref={button}
        type="button"
        class="xbtn mono root"
        aria-haspopup="menu"
        aria-expanded={open}
        title={root}
        onClick={() => setOpen((v) => !v)}
      >
        {shortPath(root, home)} <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <div class="wsmenu" role="menu" aria-label="Workspaces" onKeyDown={onMenuKey}>
          {rows.map((w) => (
            <button
              key={w.root}
              type="button"
              role="menuitem"
              tabIndex={-1}
              class={w.root === root ? 'wsm on' : 'wsm'}
              title={w.root}
              onClick={() => go(addressPath(w.root, home))}
            >
              <span class="mono">{shortPath(w.root, home)}</span>
            </button>
          ))}
          <button type="button" role="menuitem" tabIndex={-1} class="wsm" onClick={() => go('/')}>
            All workspaces
          </button>
        </div>
      )}
    </div>
  )
}
