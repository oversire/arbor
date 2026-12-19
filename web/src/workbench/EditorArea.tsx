import type { JSX } from 'preact'
import { isFileTarget, type Tab } from '../state/store'
import { EditorBar } from './EditorBar'
import { useServices } from './registry'
import { tabListKeys } from './roving'

export function EditorArea(): JSX.Element {
  const services = useServices()
  const { store, registry, explorer, edit } = services
  const tabs = store.tabs.value
  const active = store.activeTab.value
  const Editor = active ? registry.editorFor(active.target)?.component : undefined
  const files = tabs.filter((t) => isFileTarget(t.target))
  const mixed = new Set(files.map((t) => t.target.worktree)).size > 1
  const rootName = store.root.value?.path.split('/').filter(Boolean).pop() ?? 'root'
  const where = (t: Tab) => explorer.worktree(t.target.worktree)?.name ?? (t.target.worktree || rootName)
  const titleOf = (t: Tab) => registry.editorFor(t.target)?.label?.(t.target, services) ?? t.title

  return (
    <section class="wb-editor" aria-label="Editor">
      <div class="xtabs" role="tablist" aria-label="Open files" onKeyDown={tabListKeys}>
        {tabs.map((t) => {
          const on = t.id === active?.id
          const file = isFileTarget(t.target)
          const title = titleOf(t)
          return (
            <div key={t.id} class={on ? 'xtab on' : 'xtab'} data-preview={t.preview}>
              <button
                type="button"
                role="tab"
                aria-selected={on}
                tabIndex={on ? 0 : -1}
                title={
                  file ? `${where(t)}: ${t.target.path}${t.target.ref ? ` @ ${t.target.ref}` : ''}` : title
                }
                onClick={() => store.activate(t.id)}
                onDblClick={() => store.open(t.target)}
                onMouseDown={(e) => e.button === 1 && e.preventDefault()}
                onAuxClick={(e) => {
                  if (e.button === 1) store.close(t.id)
                }}
              >
                <span class={t.preview ? 'ttl preview' : 'ttl'}>{title}</span>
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
                {mixed && file && <span class="meta">{where(t)}</span>}
              </button>
              <button type="button" class="x" aria-label={`Close ${title}`} onClick={() => store.close(t.id)}>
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
