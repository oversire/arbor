import type { JSX } from 'preact'
import type { Tab } from '../state/store'
import { EditorBar } from './EditorBar'
import { useServices } from './registry'
import { tabListKeys } from './roving'

export function EditorArea(): JSX.Element {
  const { store, registry, explorer, edit } = useServices()
  const tabs = store.tabs.value
  const active = store.activeTab.value
  const Editor = active ? registry.editorFor(active.target)?.component : undefined
  const mixed = new Set(tabs.map((t) => t.target.worktree)).size > 1
  const where = (t: Tab) => explorer.worktree(t.target.worktree)?.name ?? t.target.worktree

  return (
    <section class="wb-editor" aria-label="Editor">
      <div class="xtabs" role="tablist" aria-label="Open files" onKeyDown={tabListKeys}>
        {tabs.map((t) => {
          const on = t.id === active?.id
          return (
            <div key={t.id} class={on ? 'xtab on' : 'xtab'} data-preview={t.preview}>
              <button
                type="button"
                role="tab"
                aria-selected={on}
                tabIndex={on ? 0 : -1}
                title={`${where(t)}: ${t.target.path}${t.target.ref ? ` @ ${t.target.ref}` : ''}`}
                onClick={() => store.activate(t.id)}
                onDblClick={() => store.open(t.target)}
                onMouseDown={(e) => e.button === 1 && e.preventDefault()}
                onAuxClick={(e) => {
                  if (e.button === 1) store.close(t.id)
                }}
              >
                <span class={t.preview ? 'ttl preview' : 'ttl'}>{t.title}</span>
                {t.preview && <span class="vh"> (Preview)</span>}
                {edit.edits.value.get(t.id)?.dirty && (
                  <>
                    <span class="dirty" aria-hidden="true">
                      ●
                    </span>
                    <span class="vh"> (not saved)</span>
                  </>
                )}
                {t.target.kind === 'diff' && <span class="meta">diff</span>}
                {mixed && <span class="meta">{where(t)}</span>}
              </button>
              <button
                type="button"
                class="x"
                aria-label={`Close ${t.title}`}
                onClick={() => store.close(t.id)}
              >
                ×
              </button>
            </div>
          )
        })}
      </div>
      <EditorBar />
      <div class="xbody">
        {!active && (
          <p class="welcome">
            Open a file from the explorer, or press the shortcut for “Go to file”. Press ? for all shortcuts.
          </p>
        )}
        {active && Editor && <Editor key={active.id} target={active.target} />}
        {active && !Editor && <p class="welcome">No editor for this file.</p>}
      </div>
    </section>
  )
}
