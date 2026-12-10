import { describe, expect, it } from 'vitest'
import { ApiClient } from '../api/client'
import type { Candidate, CleanPlan, CleanSignal } from '../api/types'
import { CleanModel, defaultSelection } from './clean'
import { createStore } from './store'

const storage = { getItem: () => null, setItem: () => undefined } as unknown as Storage

function item(id: string, o: Partial<Candidate> & { group?: string; branch?: string } = {}): Candidate {
  const signals: CleanSignal[] = o.signals ?? ['merged']
  return {
    worktree: {
      id,
      repo: 'r',
      name: id,
      path: `/w/${id}`,
      branch: o.branch ?? `b-${id}`,
      head: 'h',
      group: o.group ?? '',
      nested_in: '',
      lock_reason: '',
      main: false,
      detached: false,
      locked: false,
      prunable: false,
      gone: false,
      inside: true,
    },
    signals,
    blocked: o.blocked ?? false,
    needs_force: o.needs_force ?? false,
    reasons: [],
    ahead: 0,
    unpushed: 0,
    dirty_files: 0,
    last_change: '2024-01-01T00:00:00Z',
    base: 'main',
    selected: o.selected ?? signals.includes('merged'),
    commands: [`git worktree remove /w/${id}`],
  }
}

function plan(items: Candidate[]): CleanPlan {
  return { generated_at: '2024-01-02T00:00:00Z', idle_days: 14, items }
}

type Call = { url: string; body: unknown }

function setup(first: CleanPlan, second: CleanPlan = first) {
  const calls: Call[] = []
  const plans = [first, second]
  const impl: typeof fetch = async (input, init) => {
    const url = String(input)
    calls.push({ url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    if (url.startsWith('/v1/clean/plan'))
      return new Response(JSON.stringify(plans.shift() ?? second), { status: 200 })
    return new Response(JSON.stringify({ removed: [], pruned: [], group_dirs_removed: [] }), { status: 200 })
  }
  const api = new ApiClient({ token: 't', fetch: impl })
  const store = createStore({ storage })
  return { model: new CleanModel({ api, store }), calls, store }
}

describe('defaultSelection', () => {
  it('takes the selected items and the rest of their group', () => {
    const p = plan([
      item('a', { group: 'g' }),
      item('b', { group: 'g', signals: ['idle'], selected: false }),
      item('c', { group: 'g', signals: ['locked'], blocked: true, selected: false }),
      item('d', { signals: ['idle'], selected: false }),
    ])
    expect([...defaultSelection(p)].sort()).toEqual(['a', 'b'])
  })
})

describe('CleanModel', () => {
  it('toggles a group as one unit', async () => {
    const { model } = setup(plan([item('a', { group: 'g' }), item('b', { group: 'g' }), item('c')]))
    await model.loadPlan()
    expect([...model.selection.value].sort()).toEqual(['a', 'b', 'c'])
    model.toggle('a')
    expect([...model.selection.value]).toEqual(['c'])
    model.toggle('b')
    expect([...model.selection.value].sort()).toEqual(['a', 'b', 'c'])
  })

  it('keeps a risky item out until the branch name matches', async () => {
    const risky = item('d', { signals: ['dirty'], needs_force: true, selected: false, branch: 'feat' })
    const { model } = setup(plan([risky]))
    await model.loadPlan()
    model.toggle('d')
    expect(model.toRemove.value).toEqual([])
    model.typeConfirm('d', 'fea')
    expect(model.toRemove.value).toEqual([])
    model.typeConfirm('d', 'feat')
    expect(model.toRemove.value.map((c) => c.worktree.id)).toEqual(['d'])
    expect(model.preview.value).toEqual(['git worktree remove /w/d'])
  })

  it('never removes a blocked item', async () => {
    const { model } = setup(plan([item('m', { signals: ['main'], blocked: true, selected: false })]))
    await model.loadPlan()
    model.toggle('m')
    model.selection.value = new Set(['m'])
    expect(model.toRemove.value).toEqual([])
  })

  it('sends a confirm and the force flag, then loads the plan again', async () => {
    const risky = item('d', { signals: ['dirty'], needs_force: true, selected: false, branch: 'feat' })
    const { model, calls } = setup(plan([item('a'), risky]), plan([]))
    await model.loadPlan()
    model.toggle('d')
    model.typeConfirm('d', 'feat')
    await model.apply()
    const post = calls.find((c) => c.url.includes('/worktrees/remove'))
    expect(post?.body).toEqual({ worktree: ['a', 'd'], force: true, confirm: true })
    expect(model.plan.value.state).toBe('ready')
    expect(model.items()).toEqual([])
    expect(model.result.value?.removed).toEqual([])
  })

  it('sends force false when no item needs it', async () => {
    const { model, calls } = setup(plan([item('a')]), plan([]))
    await model.loadPlan()
    await model.apply()
    expect(calls.find((c) => c.url.includes('/worktrees/remove'))?.body).toEqual({
      worktree: ['a'],
      force: false,
      confirm: true,
    })
  })
})
