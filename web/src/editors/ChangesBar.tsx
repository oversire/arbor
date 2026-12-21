import type { JSX } from 'preact'
import { useState } from 'preact/hooks'
import type { ChangesModel, StatusGroup } from '../state/changes'

type BaseChoice = 'default' | 'checkout' | 'ref'

const STATUS: { group: StatusGroup; letter: string; word: string }[] = [
  { group: 'new', letter: 'A', word: 'New' },
  { group: 'changed', letter: 'M', word: 'Changed' },
  { group: 'deleted', letter: 'D', word: 'Deleted' },
]

// The controls of the changes page: base, grouping, repo, part, status and text filters.
export function ChangesBar(props: { model: ChangesModel }): JSX.Element {
  const { model } = props
  const state = model.result.value
  const result = state.state === 'ready' ? state.value : undefined
  const filter = model.filter.value
  const base = result?.base ?? ''
  const [pickedBase, setPickedBase] = useState<BaseChoice | null>(null)
  const [refText, setRefText] = useState('')
  const fromBase: BaseChoice = base === '' ? 'default' : base === 'checkout' ? 'checkout' : 'ref'
  const choice = pickedBase ?? fromBase
  const repos = result ? [...new Set(result.parts.flatMap((p) => p.repos.map((r) => r.name)))].sort() : []
  const parts = result?.parts ?? []

  const changeBase = (value: string) => {
    const next = value as BaseChoice
    setPickedBase(next)
    if (next === 'default') {
      setRefText('')
      model.setBase(undefined)
    } else if (next === 'checkout') {
      model.setBase('checkout')
    } else if (refText) {
      model.setBase(refText)
    }
  }

  const toggleStatus = (group: StatusGroup) => {
    const hidden = new Set(filter.hidden)
    if (hidden.has(group)) hidden.delete(group)
    else hidden.add(group)
    model.filter.value = { ...filter, hidden }
  }

  return (
    <div class="xbar chg-bar" role="toolbar" aria-label="Changes filters">
      <label class="chg-field">
        <span class="meta">Base</span>
        <select
          class="tsel"
          aria-label="Base"
          value={choice}
          onChange={(e) => changeBase(e.currentTarget.value)}
        >
          <option value="default">Base of each repo</option>
          <option value="checkout">Main checkout</option>
          <option value="ref">Ref…</option>
        </select>
      </label>
      {choice === 'ref' && (
        <input
          class="tsel"
          type="text"
          aria-label="Base ref"
          placeholder="ref"
          value={refText || (fromBase === 'ref' ? base : '')}
          onInput={(e) => {
            const value = e.currentTarget.value
            setRefText(value)
            model.setBase(value || undefined)
          }}
        />
      )}
      <fieldset class="tseg" aria-label="Grouping">
        <button
          type="button"
          aria-pressed={model.grouping.value === 'part'}
          onClick={() => model.setGrouping('part')}
        >
          By part
        </button>
        <button
          type="button"
          aria-pressed={model.grouping.value === 'repo'}
          onClick={() => model.setGrouping('repo')}
        >
          By repo
        </button>
      </fieldset>
      <select
        class="tsel"
        aria-label="Repo filter"
        value={filter.repo ?? ''}
        onChange={(e) => {
          const next = { ...filter }
          if (e.currentTarget.value) next.repo = e.currentTarget.value
          else delete next.repo
          model.filter.value = next
        }}
      >
        <option value="">All repos</option>
        {repos.map((r) => (
          <option key={r} value={r}>
            {r}
          </option>
        ))}
      </select>
      <select
        class="tsel"
        aria-label="Part filter"
        value={filter.part ?? ''}
        onChange={(e) => {
          const next = { ...filter }
          if (e.currentTarget.value) next.part = e.currentTarget.value
          else delete next.part
          model.filter.value = next
        }}
      >
        <option value="">All parts</option>
        {parts.map((p) => (
          <option key={p.id} value={p.id}>
            {p.key}
          </option>
        ))}
      </select>
      <fieldset class="tseg" aria-label="Status">
        {STATUS.map((s) => (
          <button
            key={s.group}
            type="button"
            aria-pressed={!filter.hidden.has(s.group)}
            onClick={() => toggleStatus(s.group)}
          >
            <span class={`sl st-${s.letter}`}>{s.letter}</span> {s.word}
          </button>
        ))}
      </fieldset>
      <input
        class="tsel chg-search"
        type="search"
        aria-label="Search the changed files"
        placeholder="Search"
        value={filter.query}
        onInput={(e) => {
          model.filter.value = { ...filter, query: e.currentTarget.value }
        }}
      />
      <label class="chg-check">
        <input
          type="checkbox"
          checked={filter.hideClean}
          onChange={(e) => {
            model.filter.value = { ...filter, hideClean: e.currentTarget.checked }
          }}
        />
        Hide clean repos
      </label>
    </div>
  )
}
