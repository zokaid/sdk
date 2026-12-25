// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The kit against a stand-in for ZOKA ID: what it sends, and how it reads each answer. ZOKA ID's own suite runs the
// same calls against ZOKA ID itself.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ZokaID, ZokaIDError, GIVEN, SAME, ANTHROPIC, OLLAMA, INTEGRATION_CHANGED, SOCKET_PATH } from '../zokaid.js'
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

test('with socket: false — the uptime Action’s — notify sends the key and the notice over HTTP, and reads given and same', async (t) => {
  let n = 0
  const s = await stub((req) => (req.method === 'POST' && req.url === '/api/v1/notifications' ? json(200, { data: { id: '01ABC', state: n++ ? SAME : GIVEN } }) : undefined))
  t.after(s.close)
  const zid = new ZokaID({ issuer: s.origin, apiKey: 'pid_secret', socket: false })
  const until = new Date(Date.now() + 3600_000)
  const notice = { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupeKey: 't42', expiresAt: until }
  assert.deepEqual(await zid.notify(notice), { id: '01ABC', state: 'given' })
  assert.deepEqual(await zid.notify(notice), { id: '01ABC', state: 'same' })
  const sent = s.seen[0]
  assert.equal(sent.headers.authorization, 'Bearer pid_secret')
  assert.equal(sent.headers['content-type'], 'application/json')
  assert.deepEqual(JSON.parse(sent.body), { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupe_key: 't42', expires_at: until.getTime() })
})

test('with socket: false, a notice past the day’s cap throws capped, with when to come back', async (t) => {
  const s = await stub(() => json(429, { error: { code: 'capped', message: 'counted, not given' } }, { 'retry-after': '3600' }))
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin, apiKey: 'pid_x', socket: false }).notify({ account: 'a', title: 't' }), (e) => e.code === 'capped' && e.status === 429 && e.retryAfter === 3600)
})

test('with socket: false, withdraw sends DELETE with the id and the account, and reads not_found', async (t) => {
  let gone = false
  const s = await stub((req) => {
    if (req.method !== 'DELETE') return undefined
    if (gone) return json(404, { error: { code: 'not_found', message: 'this product gave this account no such notice' } })
    gone = true
    return json(200, { data: { withdrawn: true } })
  })
  t.after(s.close)
  const zid = new ZokaID({ issuer: s.origin, apiKey: 'pid_x', socket: false })
  assert.equal(await zid.withdraw('acc 1', '01/A'), undefined)
  assert.equal(s.seen[0].url, '/api/v1/notifications/01%2FA?account=acc%201')
  await assert.rejects(zid.withdraw('acc 1', '01/A'), (e) => e.code === 'not_found' && e.status === 404)
})

// sockets stands in for @arpabet/vrpc's client (createClient): each socket answers a call by the route the test gives —
// (name, args) => the answer, or a throw —; it keeps how each socket was opened, and what each call was sent.
// dialFails: the first sockets are not opened, as at a replica of an older release, which has none; refused: no
// socket is opened for the key.
function sockets(route, { dialFails = 0, refused = false } = {}) {
  const opened = []
  const calls = []
  const createClient = (opts) => {
    opened.push(opts)
    const n = opened.length
    let status = 'idle'
    return {
      get status() {
        return status
      },
      async connect() {
        if (n <= dialFails) throw vrpcError(7, 'websocket closed during dial (code 1006)')
        if (refused) throw vrpcError(8, 'authentication failed')
        status = 'open'
      },
      async call(name, args) {
        calls.push([n, name, args])
        return route(name, args)
      },
      close() {
        status = 'closed'
      },
    }
  }
  return { createClient, opened, calls }
}

// vrpcError is an error as @arpabet/vrpc's client throws it: value-rpc's code, and what was said.
function vrpcError(code, detail) {
  const e = new Error(`vrpc ${code}: ${detail}`)
  e.code = code
  e.detail = detail
  return e
}

test('notify gives the notice on the service API’s socket, and reads given, same, and the refusals by the service API’s words', async () => {
  let n = 0
  const s = sockets((name, args) => {
    if (name !== 'notices.give') return undefined
    if (args.account === 'capped') throw vrpcError(6, 'function notices.give: capped: this product has given this account its notices of the day: this one was counted, not given')
    if (args.account === 'busy') throw vrpcError(6, 'function notices.give: rate_limited: too many calls; slow down')
    if (args.account === 'nobody') throw vrpcError(3, 'function notices.give: not_found: no such account')
    return { id: '01ABC', state: n++ ? SAME : GIVEN }
  })
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_secret', createClient: s.createClient })
  const until = new Date(Date.now() + 3600_000)
  const notice = { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupeKey: 't42', expiresAt: until }
  assert.deepEqual(await zid.notify(notice), { id: '01ABC', state: 'given' })
  assert.deepEqual(await zid.notify({ account: 'acc1', title: 'Again', dedupeKey: 't42' }), { id: '01ABC', state: 'same' })
  assert.deepEqual(s.calls[0], [1, 'notices.give', { account: 'acc1', title: 'Your table is ready', text: 'Three players wait.', link: 'https://games.example/t/42', dedupe_key: 't42', expires_at: until.getTime() }])
  assert.deepEqual(s.calls[1], [1, 'notices.give', { account: 'acc1', title: 'Again', text: '', link: '', dedupe_key: 't42' }])
  await assert.rejects(zid.notify({ account: 'capped', title: 't' }), (e) => e instanceof ZokaIDError && e.code === 'capped' && e.status === 429 && e.retryAfter === 3600 && /counted, not given/.test(e.message))
  await assert.rejects(zid.notify({ account: 'busy', title: 't' }), (e) => e.code === 'rate_limited' && e.status === 429 && e.retryAfter === 10)
  await assert.rejects(zid.notify({ account: 'nobody', title: 't' }), (e) => e.code === 'not_found' && e.status === 404 && e.retryAfter === 0)
  assert.equal(s.opened.length, 1)
  assert.equal(s.opened[0].auth, 'pid_secret')
})

test('withdraw takes the notice back on the socket, and reads not_found', async () => {
  let gone = false
  const s = sockets((name) => {
    if (name !== 'notices.withdraw') return undefined
    if (gone) throw vrpcError(3, 'function notices.withdraw: not_found: this product gave this account no such notice')
    gone = true
    return {}
  })
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: s.createClient })
  assert.equal(await zid.withdraw('acc 1', '01/A'), undefined)
  assert.deepEqual(s.calls[0], [1, 'notices.withdraw', { account: 'acc 1', id: '01/A' }])
  await assert.rejects(zid.withdraw('acc 1', '01/A'), (e) => e.code === 'not_found' && e.status === 404)
})

test('with socket: false no socket is opened: the AI models are on it alone', async () => {
  const s = sockets(() => ({ models: [] }))
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: s.createClient, socket: false })
  await assert.rejects(zid.aiModels(), /socket alone/)
  await assert.rejects(zid.reportAIUsage('int_1', { model: 'm' }), /socket alone/)
  assert.equal(s.opened.length, 0)
})

const ollama = { id: 'int_1', type: OLLAMA, name: 'The cluster’s Llama', url: 'http://ollama.ollama.svc.cluster.local:11434', model: 'llama3.2:3b', models: ['llama3.2:3b', 'qwen2.5:7b'], version: '3' }
// a provider as an older ZOKA ID says it: one model alone
const claude = { id: 'int_2', type: ANTHROPIC, name: 'Claude', url: 'https://api.anthropic.com', model: 'claude-sonnet-5-5', api_key: 'sk-ant-secret', version: '7' }

test('aiModels opens the service API’s socket with the key, and reads the providers and their models in the kit’s words', async () => {
  const s = sockets((name) => (name === 'ai.models' ? { models: [ollama, claude] } : undefined))
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_secret', createClient: s.createClient })
  const models = await zid.aiModels()
  assert.deepEqual(models, [
    { id: 'int_1', type: 'ollama', name: 'The cluster’s Llama', url: 'http://ollama.ollama.svc.cluster.local:11434', model: 'llama3.2:3b', models: ['llama3.2:3b', 'qwen2.5:7b'], apiKey: '', version: '3' },
    { id: 'int_2', type: 'anthropic', name: 'Claude', url: 'https://api.anthropic.com', model: 'claude-sonnet-5-5', models: ['claude-sonnet-5-5'], apiKey: 'sk-ant-secret', version: '7' },
  ])
  assert.equal(s.opened.length, 1)
  assert.equal(s.opened[0].url, 'wss://zokaid.example' + SOCKET_PATH)
  assert.equal(s.opened[0].auth, 'pid_secret')
  assert.equal(s.opened[0].reconnect, false)
  assert.deepEqual(s.calls, [[1, 'ai.models', {}]])
  assert.equal(INTEGRATION_CHANGED, 'integration.changed')
  // the next calls on the same socket; closed, and opened again by the call after
  await zid.aiModels()
  zid.close()
  await zid.aiModels()
  assert.deepEqual(s.calls.map(([n]) => n), [1, 1, 2])
})

test('reportAIUsage says what was spent, and reads the refusals by the service API’s words', async () => {
  const s = sockets((name, args) => {
    if (args.model === 'gpt-9') throw vrpcError(3, 'function ai.usage: invalid_request: the provider does not offer the model gpt-9')
    if (args.integration === 'int_9') throw vrpcError(8, 'function ai.usage: forbidden: this AI model is not given to this product')
    if (args.integration === 'int_0') throw vrpcError(3, 'function ai.usage: not_found: there is no such AI model, or it is switched off')
    return {}
  })
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: s.createClient })
  assert.equal(await zid.reportAIUsage('int/1', { model: 'qwen2.5:7b', calls: 3, inputTokens: 1200, outputTokens: 340 }), undefined)
  await zid.reportAIUsage('int_1', { model: 'llama3.2:3b' })
  assert.deepEqual(s.calls, [
    [1, 'ai.usage', { integration: 'int/1', model: 'qwen2.5:7b', calls: 3, input_tokens: 1200, output_tokens: 340 }],
    [1, 'ai.usage', { integration: 'int_1', model: 'llama3.2:3b', calls: 0, input_tokens: 0, output_tokens: 0 }],
  ])
  await assert.rejects(zid.reportAIUsage('int_1', { model: 'gpt-9' }), (e) => e instanceof ZokaIDError && e.code === 'invalid_request' && e.status === 400 && e.message === 'the provider does not offer the model gpt-9')
  await assert.rejects(zid.reportAIUsage('int_9', { model: 'x' }), (e) => e.code === 'forbidden' && e.status === 403)
  await assert.rejects(zid.reportAIUsage('int_0', { model: 'x' }), (e) => e.code === 'not_found' && e.status === 404)
  assert.equal(s.opened.length, 1)
})

test('aiModels: none given is an empty list; a key without the scope throws forbidden; a list that is none is not ZOKA ID’s', async () => {
  const answers = [
    () => ({ models: [] }),
    () => {
      throw vrpcError(8, 'function ai.models: forbidden: this key does not have the scope integrations:read:ai')
    },
    () => ({ models: { id: 'int_1' } }),
  ]
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: sockets(() => answers.shift()()).createClient })
  assert.deepEqual(await zid.aiModels(), [])
  await assert.rejects(zid.aiModels(), (e) => e.code === 'forbidden' && e.status === 403 && /integrations:read:ai/.test(e.message))
  await assert.rejects(zid.aiModels(), (e) => e.code === 'bad_answer')
})

test('aiModel asks by the id, and reads not_found and forbidden', async () => {
  const s = sockets((name, { integration }) => {
    if (integration === 'int/1') return { models: [{ id: 'int/1', type: 'openai', name: 'A gateway', url: 'https://llm.example/v1', model: 'gpt-4o-mini', api_key: 'sk-x', version: '1' }] }
    if (integration === 'int/2') throw vrpcError(3, 'function ai.models: not_found: there is no such AI model, or it is switched off')
    throw vrpcError(8, 'function ai.models: forbidden: this AI model is not given to this product')
  })
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: s.createClient })
  const m = await zid.aiModel('int/1')
  assert.deepEqual(s.calls[0], [1, 'ai.models', { integration: 'int/1' }])
  assert.equal(m.apiKey, 'sk-x')
  assert.equal(m.url, 'https://llm.example/v1')
  await assert.rejects(zid.aiModel('int/2'), (e) => e.code === 'not_found' && e.status === 404)
  await assert.rejects(zid.aiModel('int/3'), (e) => e.code === 'forbidden' && e.status === 403)
  await assert.rejects(zid.aiModel(''), (e) => e.code === 'invalid_request')
  assert.equal(s.calls.length, 3)
})

test('the minute of a roll: a replica with no socket, one that goes, one that does not know the call — each made again on a fresh socket', async () => {
  let draining = 1
  let unknown = 1
  const s = sockets(
    (name) => {
      if (name === 'ai.usage' && unknown-- > 0) throw vrpcError(5, 'function not found ai.usage')
      if (draining-- > 0) throw vrpcError(7, 'draining: this replica of ZOKA ID is going away; try again')
      return { models: [] }
    },
    { dialFails: 1 },
  )
  const zid = new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: s.createClient })
  assert.deepEqual(await zid.aiModels(), [])
  // the first socket was not opened, the second's call was refused by a replica that goes: made on the third
  assert.equal(s.opened.length, 3)
  assert.deepEqual(s.calls.map(([n, name]) => n + ' ' + name), ['2 ai.models', '3 ai.models'])
  await zid.reportAIUsage('int_1', { model: 'm' })
  assert.deepEqual(s.calls.map(([n, name]) => n + ' ' + name).slice(2), ['3 ai.usage', '4 ai.usage'])
})

test('a key that is not known throws unauthorized at once — said by the call, or by the door; no socket at all, unreachable after some tries', async () => {
  const notKnown = sockets(() => {
    throw vrpcError(8, 'function ai.models: unauthorized: this key is not known')
  })
  await assert.rejects(new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_nobody', createClient: notKnown.createClient }).aiModels(), (e) => e.code === 'unauthorized' && e.status === 401 && e.message === 'this key is not known')
  assert.equal(notKnown.calls.length, 1)
  const refused = sockets(() => ({ models: [] }), { refused: true })
  await assert.rejects(new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_nobody', createClient: refused.createClient }).aiModels(), (e) => e.code === 'unauthorized' && e.status === 401)
  assert.equal(refused.opened.length, 1)
  const none = sockets(() => ({ models: [] }), { dialFails: 99 })
  const began = Date.now()
  await assert.rejects(new ZokaID({ issuer: 'https://zokaid.example', apiKey: 'pid_x', createClient: none.createClient }).aiModels(), (e) => e.code === 'unreachable' && /closed during dial/.test(e.message))
  assert.equal(none.opened.length, 5)
  assert.ok(Date.now() - began >= 7000, 'half a second, then one, two and four')
})

test('a call that needs the key is not made without it', async (t) => {
  const s = await stub(() => json(200, { data: {} }))
  t.after(s.close)
  await assert.rejects(new ZokaID({ issuer: s.origin }).notify({ account: 'a', title: 't' }), /apiKey/)
  await assert.rejects(new ZokaID({ issuer: s.origin }).aiModels(), /apiKey/)
  await assert.rejects(new ZokaID({ issuer: s.origin }).reportAIUsage('int_1', { model: 'm' }), /apiKey/)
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
  await assert.rejects(new ZokaID({ issuer: s.origin, apiKey: 'pid_x', socket: false }).notify({ account: 'a', title: 't' }), (e) => e.code === 'unreachable')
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
