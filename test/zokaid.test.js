// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The kit against a stand-in for ZOKA ID: what it sends, and how it reads each answer. ZOKA ID's own suite runs the
// same calls against ZOKA ID itself.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ZokaID, ZokaIDError, GIVEN, SAME } from '../zokaid.js'
import { stub, closedPort, json } from './stub.js'

test('health asks with no key, and reads ok', async (t) => {
  const s = await stub(() => json(200, { data: { ok: true, issuer: 'https://zokaid.com', keys: 2 } }))
  t.after(s.close)
  const h = await new ZokaID({ issuer: s.origin + '/', apiKey: 'pid_x' }).health()
  assert.deepEqual(h, { ok: true, issuer: 'https://zokaid.com', keys: 2 })
  assert.equal(s.seen[0].url, '/api/v1/health')
  assert.equal(s.seen[0].headers.authorization, undefined, 'the key is not sent where it is not asked for')
})

test('health that cannot answer throws unavailable', async (t) => {
  const s = await stub(() => json(503, { error: { code: 'unavailable', message: 'ZOKA ID cannot answer right now' } }))
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin }).health(), (e) => e instanceof ZokaIDError && e.code === 'unavailable' && e.status === 503)
})

test('notify sends the key and the notice, and reads given and same', async (t) => {
  let n = 0
  const s = await stub((req) => (req.method === 'POST' && req.url === '/api/v1/notifications' ? json(200, { data: { id: '01ABC', state: n++ ? SAME : GIVEN } }) : undefined))
  t.after(s.close)
  const zid = new ZokaID({ issuer: s.origin, apiKey: 'pid_secret' })
  const until = new Date(Date.now() + 3600_000)
  const notice = { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupeKey: 't42', expiresAt: until }
  assert.deepEqual(await zid.notify(notice), { id: '01ABC', state: 'given' })
  assert.deepEqual(await zid.notify(notice), { id: '01ABC', state: 'same' })
  const sent = s.seen[0]
  assert.equal(sent.headers.authorization, 'Bearer pid_secret')
  assert.equal(sent.headers['content-type'], 'application/json')
  assert.deepEqual(JSON.parse(sent.body), { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupe_key: 't42', expires_at: until.getTime() })
})

test('a notice past the day’s cap throws capped, with when to come back', async (t) => {
  const s = await stub(() => json(429, { error: { code: 'capped', message: 'counted, not given' } }, { 'retry-after': '3600' }))
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin, apiKey: 'pid_x' }).notify({ account: 'a', title: 't' }), (e) => e.code === 'capped' && e.status === 429 && e.retryAfter === 3600)
})

test('withdraw sends DELETE with the id and the account, and reads not_found', async (t) => {
  let gone = false
  const s = await stub((req) => {
    if (req.method !== 'DELETE') return undefined
    if (gone) return json(404, { error: { code: 'not_found', message: 'this product gave this account no such notice' } })
    gone = true
    return json(200, { data: { withdrawn: true } })
  })
  t.after(s.close)
  const zid = new ZokaID({ issuer: s.origin, apiKey: 'pid_x' })
  assert.equal(await zid.withdraw('acc 1', '01/A'), undefined)
  assert.equal(s.seen[0].url, '/api/v1/notifications/01%2FA?account=acc%201')
  await assert.rejects(zid.withdraw('acc 1', '01/A'), (e) => e.code === 'not_found' && e.status === 404)
})

test('a call that needs the key is not made without it', async (t) => {
  const s = await stub(() => json(200, { data: {} }))
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin }).notify({ account: 'a', title: 't' }), /apiKey/)
  assert.equal(s.seen.length, 0)
})

test('nobody there, no answer in time, and an answer that is not ZOKA ID’s', async (t) => {
  await assert.rejects(new ZokaID({ issuer: await closedPort() }).health(), (e) => e.code === 'unreachable' && e.status === 0)

  const silent = await stub(() => 'never')
  t.after(silent.close)
  await assert.rejects(new ZokaID({ issuer: silent.origin, timeout: 200 }).health(), (e) => e.code === 'unreachable' && /no answer in 0.2 s/.test(e.message))

  const proxy = await stub(() => [502, { 'content-type': 'text/html' }, '<html>Bad gateway</html>'])
  t.after(proxy.close)
  await assert.rejects(new ZokaID({ issuer: proxy.origin }).health(), (e) => e.code === 'bad_answer' && e.status === 502)
})

test('the key is not followed to another address', async (t) => {
  const elsewhere = await stub(() => json(200, { data: { id: 'x', state: 'given' } }))
  t.after(elsewhere.close)
  const s = await stub(() => [307, { location: elsewhere.origin + '/api/v1/notifications' }, ''])
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin, apiKey: 'pid_x' }).notify({ account: 'a', title: 't' }), (e) => e.code === 'unreachable')
  assert.equal(elsewhere.seen.length, 0)
})

test('a key goes over https, or to this machine alone', () => {
  assert.throws(() => new ZokaID({ issuer: 'http://zokaid.com', apiKey: 'pid_x' }), /over https, not to http:\/\/zokaid\.com/)
  assert.throws(() => new ZokaID({ issuer: 'http://127.0.0.1.example.com', apiKey: 'pid_x' }), /over https/)
  for (const issuer of ['https://zokaid.com', 'http://127.0.0.1:24900', 'http://localhost:8080/', 'http://[::1]:9000']) new ZokaID({ issuer, apiKey: 'pid_x' })
  assert.equal(new ZokaID({ issuer: 'http://zokaid.com' }).issuer, 'http://zokaid.com', 'with no key, health may be asked anywhere')
})

test('a key is refused where there is a document', () => {
  globalThis.document = {}
  try {
    assert.throws(() => new ZokaID({ apiKey: 'pid_x' }), /stays on its server/)
    assert.equal(new ZokaID().issuer, 'https://zokaid.com', 'without a key the kit may be made anywhere')
  } finally {
    delete globalThis.document
  }
})
