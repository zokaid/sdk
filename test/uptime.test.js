// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The GitHub Action uptime against stand-ins for a site and for ZOKA ID: check and tell, and the action run as the
// runner runs it — inputs in the environment, outputs and the summary in files. ZOKA ID's own suite runs it
// against ZOKA ID itself.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { execFile } from 'node:child_process'
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { ZokaID } from '../zokaid.js'
import { check, tell } from '../uptime/index.js'
import { stub, closedPort, json } from './stub.js'

const fast = { pause: 10, timeout: 1000 }

test('a site is up at its first 2xx, redirects followed', async (t) => {
  const s = await stub((req) => (req.url === '/' ? [301, { location: '/home' }, ''] : [200, { 'content-type': 'text/html' }, '<html></html>']))
  t.after(s.close)
  const r = await check(s.origin + '/', fast)
  assert.equal(r.up, true)
  assert.equal(r.status, 200)
  assert.equal(r.tries, 1)
  assert.equal(s.seen[0].headers['user-agent'], 'zokaid-uptime')
})

test('ZOKA ID’s health is up only when it says ok', async (t) => {
  let answer = json(200, { data: { ok: true, issuer: 'x', keys: 2 } })
  const s = await stub(() => answer)
  t.after(s.close)
  assert.equal((await check(s.origin + '/api/v1/health', fast)).up, true)
  answer = json(200, { data: { ok: false } })
  const notOk = await check(s.origin + '/api/v1/health', { ...fast, tries: 1 })
  assert.equal(notOk.up, false)
  assert.equal(notOk.status, 200)
  assert.equal(notOk.error, 'ZOKA ID did not say ok')
  answer = json(503, { error: { code: 'unavailable' } })
  const r = await check(s.origin + '/api/v1/health', { ...fast, tries: 2 })
  assert.equal(r.up, false)
  assert.equal(r.error, 'HTTP 503')
  assert.equal(r.tries, 2)
})

test('a try that fails is tried again', async (t) => {
  let n = 0
  const s = await stub(() => (n++ === 0 ? 'never' : [200, {}, 'ok']))
  t.after(s.close)
  const r = await check(s.origin + '/', { pause: 10, timeout: 200, tries: 3 })
  assert.equal(r.up, true)
  assert.equal(r.tries, 2)
})

test('no answer in time, and nobody there', async (t) => {
  const s = await stub(() => 'never')
  t.after(s.close)
  const r = await check(s.origin + '/', { pause: 10, timeout: 100, tries: 2 })
  assert.equal(r.up, false)
  assert.equal(r.status, 0)
  assert.equal(r.error, 'no answer in 0.1 s')
  const gone = await check((await closedPort()) + '/', { ...fast, tries: 1 })
  assert.equal(gone.up, false)
  assert.equal(gone.error, 'ECONNREFUSED')
})

test('tell gives each account one notice a day for the address', async (t) => {
  const given = new Set()
  const z = await stub((req, body) => {
    const n = JSON.parse(body)
    if (n.account === 'capped') return json(429, { error: { code: 'capped', message: 'counted, not given' } }, { 'retry-after': '3600' })
    const state = given.has(n.account + n.dedupe_key) ? 'same' : 'given'
    given.add(n.account + n.dedupe_key)
    return json(200, { data: { id: 'n-' + n.account, state } })
  })
  t.after(z.close)
  const zid = new ZokaID({ issuer: z.origin, apiKey: 'pid_x', socket: false })
  const r = { up: false, status: 503, ms: 12, tries: 3, error: 'HTTP 503' }
  const url = 'https://games.example/'
  assert.deepEqual(await tell(zid, ['a1', 'capped'], url, r, 'https://github.com/example/games/actions/runs/7'), ['given', 'capped: counted, not given'])
  assert.deepEqual(await tell(zid, ['a1'], url, r, 'http://not-tls.example/run'), ['same'])
  const first = JSON.parse(z.seen[0].body)
  assert.equal(first.title, 'games.example is down')
  assert.match(first.text, /^Asked https:\/\/games\.example\/ 3 times from GitHub Actions, the last at \d\d:\d\d UTC: HTTP 503\.$/)
  assert.equal(first.link, 'https://github.com/example/games/actions/runs/7')
  assert.equal(first.dedupe_key, 'uptime https://games.example/')
  assert.ok(first.expires_at > Date.now() + 23 * 3600_000)
  assert.equal(JSON.parse(z.seen[2].body).link, '', 'a link that is not https is left out')
})

// run starts the action as the runner does — node uptime/index.js, the inputs as INPUT_<NAME> — and answers its exit
// code, what it printed, its outputs and its summary.
function run(inputs) {
  const dir = mkdtempSync(join(tmpdir(), 'uptime-'))
  const out = join(dir, 'output'), sum = join(dir, 'summary')
  writeFileSync(out, '')
  writeFileSync(sum, '')
  const env = { PATH: process.env.PATH, GITHUB_OUTPUT: out, GITHUB_STEP_SUMMARY: sum, GITHUB_SERVER_URL: 'https://github.com', GITHUB_REPOSITORY: 'example/games', GITHUB_RUN_ID: '7' }
  for (const [k, v] of Object.entries(inputs)) env['INPUT_' + k.toUpperCase()] = v
  const main = fileURLToPath(new URL('../uptime/index.js', import.meta.url))
  return new Promise((done) => {
    execFile(process.execPath, [main], { env, timeout: 30_000 }, (err, stdout) => {
      const outputs = Object.fromEntries(readFileSync(out, 'utf8').trim().split('\n').filter(Boolean).map((l) => l.split(/=(.*)/s).slice(0, 2)))
      done({ code: err ? err.code : 0, stdout, outputs, summary: readFileSync(sum, 'utf8') })
    })
  })
}

test('the action: up', async (t) => {
  const s = await stub(() => [200, {}, 'ok'])
  t.after(s.close)
  const r = await run({ url: s.origin + '/', tries: '1' })
  assert.equal(r.code, 0)
  assert.equal(r.outputs.up, 'true')
  assert.equal(r.outputs.status, '200')
  assert.equal(r.outputs.error, '')
  assert.match(r.summary, /is up — HTTP 200/)
})

test('the action: down, and the accounts told through ZOKA ID', async (t) => {
  const z = await stub((req, body) => json(200, { data: { id: 'n1', state: 'given' } }))
  t.after(z.close)
  const site = await closedPort()
  const host = new URL(site).host
  const r = await run({ url: site + '/', tries: '1', timeout: '2', zokaid: z.origin, 'zokaid-key': 'pid_secret', notify: 'acc1, acc2' })
  assert.equal(r.code, 1)
  assert.equal(r.outputs.up, 'false')
  assert.equal(r.outputs.status, '0')
  assert.equal(r.outputs.error, 'ECONNREFUSED')
  assert.ok(r.stdout.includes(`::error title=${host.replace(':', '%3A')} is down::${site}/: ECONNREFUSED — asked once`), r.stdout)
  assert.equal(z.seen.length, 2)
  assert.deepEqual(z.seen.map((q) => JSON.parse(q.body).account), ['acc1', 'acc2'])
  assert.ok(z.seen.every((q) => q.headers.authorization === 'Bearer pid_secret'))
  assert.equal(JSON.parse(z.seen[0].body).link, 'https://github.com/example/games/actions/runs/7')
  assert.ok(!r.stdout.includes('acc1') && !r.stdout.includes('pid_secret'), 'neither the accounts nor the key are printed')
  assert.match(r.summary, /is down — ECONNREFUSED, asked once\. Told through ZOKA ID: 2 of 2\./)
})

test('the action: down, with half of what telling takes', async (t) => {
  const r = await run({ url: (await closedPort()) + '/', tries: '1', notify: 'acc1' })
  assert.equal(r.code, 1)
  assert.match(r.stdout, /::warning title=not told::nobody was told through ZOKA ID: that takes both zokaid-key and notify/)
})

test('the action: a key is not sent to a ZOKA ID of plain http', async () => {
  const r = await run({ url: (await closedPort()) + '/', tries: '1', zokaid: 'http://zokaid.example', 'zokaid-key': 'pid_secret', notify: 'acc1' })
  assert.equal(r.code, 1)
  assert.ok(r.stdout.includes("::warning title=not told::zokaid: a product's key goes to ZOKA ID over https, not to http://zokaid.example\n"), r.stdout)
  assert.ok(!r.stdout.includes('could not be told'), 'nothing was asked of ZOKA ID')
  assert.match(r.summary, /Told through ZOKA ID: 0 of 1\./)
})

test('the action: a url that is not an address', async () => {
  const r = await run({ url: 'not an address' })
  assert.equal(r.code, 2)
  assert.match(r.stdout, /::error title=uptime::the url "not an address" is not an address/)
})
