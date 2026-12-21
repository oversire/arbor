// Arrow keys on a tab list move the focus to the next tab and select it.
export function tabListKeys(e: KeyboardEvent): void {
  const list = e.currentTarget as HTMLElement
  const tabs = [...list.querySelectorAll<HTMLElement>('[role=tab]')]
  const at = tabs.indexOf(document.activeElement as HTMLElement)
  if (at < 0) return
  const by = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0
  const next = e.key === 'Home' ? tabs[0] : e.key === 'End' ? tabs[tabs.length - 1] : tabs[at + by]
  if (!next) return
  e.preventDefault()
  next.focus()
  next.click()
}

// Arrow keys on a menu move the focus to the next item. Home and End go to the ends.
export function menuKeys(e: KeyboardEvent): void {
  const menu = e.currentTarget as HTMLElement
  const items = [...menu.querySelectorAll<HTMLElement>('[role=menuitem]')]
  const at = items.indexOf(document.activeElement as HTMLElement)
  if (at < 0) return
  const by = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0
  const next = e.key === 'Home' ? items[0] : e.key === 'End' ? items[items.length - 1] : items[at + by]
  if (!next) return
  e.preventDefault()
  next.focus()
}
