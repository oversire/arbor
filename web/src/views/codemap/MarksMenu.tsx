import type { JSX } from 'preact'
import { useEffect, useId, useRef, useState } from 'preact/hooks'
import { MARK_GROUPS, MARK_KINDS, PRESET_LABELS, type PresetName } from '../../codemap/marks'
import { useServices } from '../../workbench/registry'

const PRESETS: readonly PresetName[] = ['cost', 'io', 'all', 'none']

// The menu of the marks: the presets and one checkbox for each kind, with its count.
export function MarksMenu(): JSX.Element {
  const { marks } = useServices()
  const [open, setOpen] = useState(false)
  const id = useId()
  const host = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const preset = marks.preset.value
  const kinds = marks.kinds.value
  const level = marks.level.value
  const counts = new Map(level.state === 'ready' ? level.value.kinds.map((k) => [k.kind, k.count]) : [])

  useEffect(() => {
    if (!open) return
    const close = () => {
      setOpen(false)
      button.current?.focus()
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      close()
    }
    const onDown = (e: PointerEvent) => {
      if (!host.current?.contains(e.target as Node)) close()
    }
    document.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onDown)
    return () => {
      document.removeEventListener('keydown', onKey)
      document.removeEventListener('pointerdown', onDown)
    }
  }, [open])

  return (
    <div class="mmw" ref={host}>
      <button
        type="button"
        class="msb"
        ref={button}
        aria-expanded={open}
        aria-controls={id}
        aria-label={`Mark kinds: ${PRESET_LABELS[preset]}`}
        onClick={() => setOpen(!open)}
      >
        {preset === 'off' ? PRESET_LABELS.off : `${PRESET_LABELS[preset]} ▾`}
      </button>
      {open && (
        <div class="mmenu" id={id}>
          <fieldset class="mseg seg">
            <legend class="vh">Presets</legend>
            {PRESETS.map((p) => (
              <button
                key={p}
                type="button"
                class="msb"
                aria-pressed={preset === p}
                onClick={() => marks.setPreset(p)}
              >
                {PRESET_LABELS[p]}
              </button>
            ))}
          </fieldset>
          {MARK_GROUPS.map((g) => (
            <fieldset key={g.group}>
              <legend>{g.title}</legend>
              {MARK_KINDS.filter((k) => k.group === g.group).map((k) => (
                <label key={k.kind} class="mmk">
                  <input
                    type="checkbox"
                    checked={kinds.has(k.kind)}
                    onChange={() => marks.toggleKind(k.kind)}
                  />
                  <b>{k.label}</b>
                  <span class="mmt">{k.text}</span>
                  <span class="mmc">{counts.get(k.kind) ?? 0}</span>
                </label>
              ))}
            </fieldset>
          ))}
        </div>
      )}
    </div>
  )
}
