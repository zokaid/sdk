// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The GitHub Action "ZOKA ID uptime" (action.yml beside it). It asks an address as a browser would — redirects
// followed — and calls the site up at the first answer of 2xx; ZOKA ID's health (/api/v1/health) is up only when it
// says ok as well. Down after every try, it fails the step and, given a product key and accounts, gives each
// account a notice through ZOKA ID under one dedupe key per address: one a day (UTC), however often the workflow
// runs. No dependencies: GitHub's runner gives Node 24, and the kit is the folder above. The Action asks from outside —
// GitHub's runners are not the product's server —, and so it asks over HTTP, which ZOKA ID keeps for that: its health,
// and the notices given from there (the kit with socket: false); the kit's socket, and its dependency, are not used.

import { appendFileSync, realpathSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { ZokaID } from '../zokaid.js'

const PAUSE = 5_000 // between two tries
const NOTICE_RUNS_OUT = 24 * 3600_000 // what a notice of an outage says is not mailed a day later

// check asks url up to tries times and answers { up, status, ms, tries, error } of the last try.
export async function check(url, { tries = 3, timeout = 10_000, pause = PAUSE, fetch = globalThis.fetch } = {}) {
  const health = isHealth(url)
  let last
  for (let i = 1; i <= tries; i++) {
    const t0 = performance.now()
    try {
      const res = await fetch(url, { redirect: 'follow', signal: AbortSignal.timeout(timeout), headers: { 'user-agent': 'zokaid-uptime' } })
      let error = ''
      if (res.status < 200 || res.status > 299) {
        error = 'HTTP ' + res.status
        await res.body?.cancel()
      } else if (health) {
        const body = await res.json().catch(() => null)
        if (body?.data?.ok !== true) error = 'ZOKA ID did not say ok'
      } else {
        await res.body?.cancel()
      }
      last = { up: !error, status: res.status, ms: Math.round(performance.now() - t0), tries: i, error }
    } catch (e) {
      const error = e?.name === 'TimeoutError' ? `no answer in ${timeout / 1000} s` : String(e?.cause?.code || e?.message || e)
      last = { up: false, status: 0, ms: Math.round(performance.now() - t0), tries: i, error }
    }
    if (last.up) return last
    if (i < tries) await new Promise((done) => setTimeout(done, pause))
  }
  return last
}

const isHealth = (url) => new URL(url).pathname.replace(/\/+$/, '').endsWith('/api/v1/health')

// tell gives each account a notice that the site is down, and answers what each call said: given, same, or why not.
export async function tell(zid, accounts, url, r, run = '') {
  const host = new URL(url).host
  const at = new Date().toISOString().slice(11, 16)
  const notice = {
    title: `${host} is down`.slice(0, 200),
    text: `Asked ${url} ${r.tries === 1 ? 'once' : r.tries + ' times'} from GitHub Actions, the last at ${at} UTC: ${r.error}.`.slice(0, 2000),
    link: run.startsWith('https://') ? run : '',
    dedupeKey: 'uptime ' + url,
    expiresAt: Date.now() + NOTICE_RUNS_OUT,
  }
  const said = []
  for (const account of accounts) {
    try {
      said.push((await zid.notify({ account, ...notice })).state)
    } catch (e) {
      said.push(e?.code ? `${e.code}: ${e.message}` : String(e))
    }
  }
  return said
}

async function main() {
  const input = (name, otherwise = '') => (process.env['INPUT_' + name.toUpperCase()] ?? '').trim() || otherwise
  const url = input('url', 'https://zokaid.com/api/v1/health')
  const tries = Math.max(1, Number.parseInt(input('tries', '3'), 10) || 3)
  const timeout = Math.max(1, Number(input('timeout', '10')) || 10) * 1000
  try {
    new URL(url)
  } catch {
    command('error', 'uptime', `the url "${url}" is not an address`)
    return 2
  }
  const r = await check(url, { tries, timeout })
  output({ up: r.up, status: r.status, ms: r.ms, error: r.error })
  const host = new URL(url).host
  if (r.up) {
    console.log(`${url} is up: HTTP ${r.status} in ${r.ms} ms`)
    summary(`**${host}** is up — HTTP ${r.status} in ${r.ms} ms.`)
    return 0
  }
  command('error', `${host} is down`, `${url}: ${r.error} — asked ${r.tries === 1 ? 'once' : r.tries + ' times'}`)
  let told = ''
  const key = input('zokaid-key')
  const accounts = input('notify').split(/[\s,]+/).filter(Boolean)
  if (key && accounts.length) {
    const env = process.env
    const run = env.GITHUB_SERVER_URL && env.GITHUB_REPOSITORY && env.GITHUB_RUN_ID ? `${env.GITHUB_SERVER_URL}/${env.GITHUB_REPOSITORY}/actions/runs/${env.GITHUB_RUN_ID}` : ''
    let zid
    try {
      zid = new ZokaID({ issuer: input('zokaid', 'https://zokaid.com'), apiKey: key, socket: false })
    } catch (e) {
      command('warning', 'not told', e.message)
    }
    const said = zid ? await tell(zid, accounts, url, r, run) : accounts.map(() => 'not asked')
    said.forEach((s, i) => {
      if (s === 'given' || s === 'same') console.log(`account ${i + 1} of ${said.length}: ${s === 'given' ? 'told through ZOKA ID' : 'told already today'}`)
      else if (zid) command('warning', 'not told', `account ${i + 1} of ${said.length} could not be told through ZOKA ID — ${s}`)
    })
    told = ` Told through ZOKA ID: ${said.filter((s) => s === 'given' || s === 'same').length} of ${said.length}.`
  } else if (key || accounts.length) {
    command('warning', 'not told', 'nobody was told through ZOKA ID: that takes both zokaid-key and notify')
  }
  summary(`**${host}** is down — ${r.error}, asked ${r.tries === 1 ? 'once' : r.tries + ' times'}.${told}`)
  return 1
}

// command writes a workflow command — an annotation on the run —, its title and message escaped as GitHub reads them.
function command(kind, title, message) {
  const data = (v) => String(v).replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A')
  console.log(`::${kind} title=${data(title).replace(/:/g, '%3A').replace(/,/g, '%2C')}::${data(message)}`)
}

function output(values) {
  const file = process.env.GITHUB_OUTPUT
  if (!file) return
  appendFileSync(file, Object.entries(values).map(([k, v]) => `${k}=${String(v).replace(/[\r\n]+/g, ' ')}\n`).join(''))
}

function summary(markdown) {
  const file = process.env.GITHUB_STEP_SUMMARY
  if (file) appendFileSync(file, markdown + '\n')
}

if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main()
}
