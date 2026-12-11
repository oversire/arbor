import { setTimeout as sleep } from 'node:timers/promises'
import { parse } from './parse.mjs'

/**
 * loadAll fetches each URL in turn. It waits between two calls.
 * @param {string[]} urls
 */
export async function loadAll(urls) {
  const out = []
  for (const u of urls) {
    const res = await fetch(u)
    out.push(parse(await res.text()))
    await sleep(10)
  }
  return out
}

export const loadOne = async (u) => parse(await (await fetch(u, { signal: AbortSignal.timeout(1000) })).text())
