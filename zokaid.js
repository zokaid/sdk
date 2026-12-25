// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// @zokaid/sdk — what a JavaScript or TypeScript product needs of ZOKA ID's service API, on its own server: give a
// person a notice under their bell and take it back, read the AI models ZOKA ID gives the product and say what it
// spent on them, and ask whether ZOKA ID is up. The SDK's Go package (github.com/zokaid/sdk) has the same calls. The
// service API is a socket — value-rpc over a WebSocket —, and ZOKA ID's health is asked over HTTP. The runtime's fetch
// and WebSocket — Node 22 or later, Deno, Bun —, and one dependency: @arpabet/vrpc, the value-rpc client the socket is
// spoken with, loaded at the first call made on it.
//
// A product's key stays on its server. A page or an app's web view — a Capacitor app is one — would hand it to
// whoever opened it: the kit refuses a key where there is a document. And it goes over https alone: a key for an
// issuer of plain http — but this machine's own, for tests — is refused before anything is sent.

export const DEFAULT_ISSUER = 'https://zokaid.com'

// What notify answers in state.
export const GIVEN = 'given' // the notice is under the person's bell
export const SAME = 'same' // given today (UTC) under the same dedupeKey: the id is that notice's, and nothing was added

// The kinds of AI provider, in type.
export const ANTHROPIC = 'anthropic' // Anthropic's Messages API, at url (https://api.anthropic.com): the key in x-api-key
export const OPENAI = 'openai' // an OpenAI API, at url with its version (https://api.openai.com/v1): the key as the bearer
export const OLLAMA = 'ollama' // Ollama's own API, at url (http://ollama.ollama.svc.cluster.local:11434): no key, unless one is given

// The event of the product event stream that says a provider given to the product changed, was switched on or off,
// deleted, or given or taken: read aiModels again.
export const INTEGRATION_CHANGED = 'integration.changed'

// Where the service API's socket is, under the issuer: value-rpc over a WebSocket, opened with the product's key.
export const SOCKET_PATH = '/api/v1/rpc'

// value-rpc's codes, as the socket's errors carry them (@arpabet/vrpc's VrpcError.code).
const INVALID_ARGUMENT = 3
const DEADLINE_EXCEEDED = 4
const NOT_FOUND = 5
const RESOURCE_EXHAUSTED = 6
const UNAVAILABLE = 7
const UNAUTHENTICATED = 8

// The service API's words for a refusal, and the HTTP status each has there: a refusal on the socket begins with one.
const STATUS = { unauthorized: 401, forbidden: 403, not_found: 404, invalid_request: 400, capped: 429, rate_limited: 429, unavailable: 503, internal: 500 }

// The seconds the service API's HTTP answer says to wait (Retry-After), for the refusals that say it.
const RETRY_AFTER = { capped: 3600, rate_limited: 10 }

// ZokaIDError is an answer that says no, or no answer. code is ZOKA ID's — invalid_request, unauthorized, forbidden,
// not_found, capped, rate_limited, unavailable — or the kit's own: unreachable (no answer in time, or no connection)
// and bad_answer (something that is not ZOKA ID's answer). status is the HTTP status, 0 with no answer; retryAfter,
// the seconds ZOKA ID said to wait (a 429), else 0.
export class ZokaIDError extends Error {
  constructor(code, message, status = 0, { retryAfter = 0, cause } = {}) {
    super(message, cause === undefined ? undefined : { cause })
    this.name = 'ZokaIDError'
    this.code = code
    this.status = status
    this.retryAfter = retryAfter
  }
}

export class ZokaID {
  // issuer is ZOKA ID's address; apiKey the product's key (pid_…), which giving and taking back a notice need, with
  // the scope notify:send, and reading the AI models and saying what was spent on them, with integrations:read:ai;
  // timeout the milliseconds a call may take. createClient stands in for @arpabet/vrpc's own, in tests.
  //
  // The calls with the key are made on the service API's socket — value-rpc over a WebSocket at the issuer's
  // /api/v1/rpc, wss:// —, which the first of them opens and the next ones use; close() closes it. ZOKA ID's releases
  // roll out replica by replica, and nobody is to notice: a replica that goes refuses a call before it makes it, and
  // one of an older release has no socket or does not know a call — nothing was made, so the call is made again on a
  // fresh socket, which reaches another replica, a few times over some seconds. A call that failed any other way is
  // not made again: that is the product's to decide.
  //
  // socket: false is for a checker that asks from outside, where the kit's dependency is not installed — the uptime
  // Action on GitHub's runners: notices are then given and taken back over HTTP, which ZOKA ID keeps for what asks from
  // outside, and no socket is opened. The AI models are on the socket alone.
  constructor({ issuer = DEFAULT_ISSUER, apiKey = '', timeout = 10_000, fetch = globalThis.fetch, createClient, socket = true } = {}) {
    if (apiKey && typeof document !== 'undefined') {
      throw new Error("zokaid: a product's key stays on its server — this runs where there is a document, a page or an app's web view, which would hand the key to whoever opened it")
    }
    if (typeof fetch !== 'function') throw new Error('zokaid: no fetch here — Node 22 or later, or pass one')
    this.issuer = String(issuer).replace(/\/+$/, '')
    if (apiKey && !/^https:\/\//i.test(this.issuer) && !/^http:\/\/(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/i.test(this.issuer)) {
      throw new Error(`zokaid: a product's key goes to ZOKA ID over https, not to ${this.issuer}`)
    }
    this.timeout = timeout
    this.#key = apiKey
    this.#fetch = fetch
    this.#createClient = createClient
    this.#socketed = socket !== false
  }

  #key
  #fetch
  #createClient
  #socketed
  #socket = null

  // close closes the service API's socket, when a call opened it; a call after opens another.
  close() {
    const c = this.#socket
    this.#socket = null
    try {
      c?.close()
    } catch {
      // closed already
    }
  }

  // health asks whether ZOKA ID can answer — its records and the keys it signs with —, with no key:
  // { ok: true, issuer, keys }. When it cannot, it throws: unavailable (503), or unreachable.
  health() {
    return this.#call('GET', '/api/v1/health')
  }

  // notify gives an account a notice: a title (at most 200 characters), a sentence (at most 2000), and what it opens
  // — a path of the portal, or an https address of the product's own. It answers { id, state }: GIVEN, or SAME when
  // the same dedupeKey was given to the account today (UTC). Past the product's notices of the day for the account it
  // throws capped (429, retryAfter): counted, not given. expiresAt — a Date or milliseconds — is when what the notice
  // says runs out: it is not mailed after that.
  async notify({ account, title, text = '', link = '', dedupeKey = '', expiresAt } = {}) {
    const until = expiresAt === undefined || expiresAt === null ? undefined : expiresAt instanceof Date ? expiresAt.getTime() : Number(expiresAt)
    if (!this.#socketed) {
      const body = { account, title, text, link, dedupe_key: dedupeKey }
      if (until !== undefined) body.expires_at = until
      return this.#call('POST', '/api/v1/notifications', body, true)
    }
    const args = { account: String(account ?? ''), title: String(title ?? ''), text: String(text ?? ''), link: String(link ?? ''), dedupe_key: String(dedupeKey ?? '') }
    if (until !== undefined) args.expires_at = until
    const answer = await this.#rpc('notices.give', args)
    if (typeof answer?.id !== 'string' || typeof answer?.state !== 'string') throw new ZokaIDError('bad_answer', `ZOKA ID at ${this.issuer} answered with no notice`)
    return { id: answer.id, state: answer.state }
  }

  // withdraw takes the product's own notice back from under the account's bell. One taken back already, or never
  // given, throws not_found (404).
  async withdraw(account, id) {
    if (!this.#socketed) {
      await this.#call('DELETE', '/api/v1/notifications/' + encodeURIComponent(id) + '?account=' + encodeURIComponent(account), undefined, true)
      return
    }
    await this.#rpc('notices.withdraw', { account: String(account ?? ''), id: String(id ?? '') })
  }

  // aiModels lists the AI providers ZOKA ID gives this product — Claude at Anthropic, OpenAI or an API that speaks
  // OpenAI's, an Ollama server —, each { id, type, name, url, model, models, apiKey, version }: url is the base address
  // the provider's own SDK takes, models the models the product may choose among — model is the first, the one to
  // take when it has no reason to choose another —, apiKey is '' where the API asks for none, and version changes
  // whenever the provider's settings do. None given is an empty list. The product calls the model itself, so what it
  // sends never passes through ZOKA ID; it reads the list at start and again when the event stream says
  // integration.changed — this kit does not read the stream yet: every few minutes, then —, and a provider switched
  // off, or no longer given to it, drops out. The answer holds the providers' keys: it stays on the server.
  async aiModels() {
    const answer = await this.#rpc('ai.models', {})
    if (!Array.isArray(answer?.models)) throw new ZokaIDError('bad_answer', `ZOKA ID at ${this.issuer} answered with no list of AI models`)
    return answer.models.map(aiModel)
  }

  // aiModel reads one AI model by its id. One that is not there, or is switched off, throws not_found (404); one that
  // is not given to this product, forbidden (403).
  async aiModel(id) {
    if (!id) throw new ZokaIDError('invalid_request', 'say which AI model: its id', 400)
    const answer = await this.#rpc('ai.models', { integration: String(id) })
    if (!Array.isArray(answer?.models) || answer.models.length !== 1) throw new ZokaIDError('bad_answer', `ZOKA ID at ${this.issuer} answered with no AI model`)
    return aiModel(answer.models[0])
  }

  // reportAIUsage says what the product spent on a model of a provider given to it since it last said — every minute
  // or so, rather than at every call —: { model, calls, inputTokens, outputTokens }, calls one when it says none.
  // ZOKA ID's console shows it, in tokens; nothing is charged by it. A model the provider does not offer throws
  // invalid_request; a provider that is not there, or is switched off, not_found.
  async reportAIUsage(id, { model, calls = 0, inputTokens = 0, outputTokens = 0 } = {}) {
    await this.#rpc('ai.usage', { integration: String(id ?? ''), model: String(model ?? ''), calls, input_tokens: inputTokens, output_tokens: outputTokens })
  }

  // #client is the socket the next call is made on: the one that is open, or a new one. One whose connection closed
  // is put aside.
  async #client() {
    if (this.#socket && this.#socket.status !== 'closed') return this.#socket
    if (!this.#key) throw new Error("zokaid: this call needs the product's key (apiKey)")
    if (!this.#socketed) throw new Error("zokaid: this call is made on the service API's socket alone, and this kit was made with socket: false")
    let create = this.#createClient
    if (!create) {
      try {
        ;({ createClient: create } = await import('@arpabet/vrpc'))
      } catch (e) {
        throw new Error("zokaid: the service API's socket needs @arpabet/vrpc, the kit's dependency — install the kit with npm", { cause: e })
      }
    }
    if (this.#socket && this.#socket.status !== 'closed') return this.#socket // another call opened one meanwhile
    this.#socket = create({
      url: this.issuer.replace(/^http/i, 'ws') + SOCKET_PATH,
      auth: this.#key,
      resume: false,
      reconnect: false, // a socket whose connection closed is put aside, and the next call opens another
      connectTimeoutMs: this.timeout,
      timeoutMs: this.timeout,
    })
    return this.#socket
  }

  // #retire sends the next calls to a fresh socket. The calls that run on this one are answered — a replica that drains
  // answers them —, and it is closed after; now, when nothing ran on it.
  #retire(c, now = false) {
    if (this.#socket === c) this.#socket = null
    const close = () => {
      try {
        c.close()
      } catch {
        // closed already
      }
    }
    if (now) close()
    else setTimeout(close, 20_000).unref?.()
  }

  async #rpc(name, args) {
    for (let again = 0; ; again++) {
      const c = await this.#client()
      let wait
      try {
        await c.connect()
      } catch (err) {
        this.#retire(c, true)
        if (err?.code === UNAUTHENTICATED) {
          throw new ZokaIDError('unauthorized', "ZOKA ID did not open the socket for this key: it is not known, or it is not a key of the family's products", 401)
        }
        if (again >= 4) throw new ZokaIDError('unreachable', `ZOKA ID at ${this.issuer}: ${said(err)}`, 0, { cause: err })
        // nothing reached ZOKA ID: a replica that goes, or one of an older release, which has no socket
        wait = 500 * 2 ** again // half a second, then one, two and four: the roll of a replica
      }
      if (wait === undefined) {
        try {
          return await c.call(name, args, { timeoutMs: this.timeout })
        } catch (err) {
          const code = err?.code
          if (code === UNAVAILABLE && /draining:/.test(said(err)) && again < 3) {
            this.#retire(c)
            wait = 200 * (again + 1)
          } else if (code === NOT_FOUND && /function not found/.test(said(err)) && again < 4) {
            this.#retire(c)
            wait = 500 * 2 ** again
          } else {
            if (code === DEADLINE_EXCEEDED || code === UNAVAILABLE) this.#retire(c)
            throw refusal(err, this.issuer)
          }
        }
      }
      await new Promise((done) => setTimeout(done, wait))
    }
  }

  async #call(method, path, body, keyed = false) {
    const headers = { accept: 'application/json' }
    if (keyed) {
      if (!this.#key) throw new Error("zokaid: this call needs the product's key (apiKey)")
      headers.authorization = 'Bearer ' + this.#key
    }
    if (body !== undefined) headers['content-type'] = 'application/json'
    let res, raw
    try {
      res = await this.#fetch(this.issuer + path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        redirect: 'error', // the issuer is exact: a key is not sent on to another address
        signal: AbortSignal.timeout(this.timeout),
      })
      raw = await res.text()
    } catch (e) {
      const why = e?.name === 'TimeoutError' ? `no answer in ${this.timeout / 1000} s` : String(e?.cause?.code || e?.message || e)
      throw new ZokaIDError('unreachable', `ZOKA ID at ${this.issuer}: ${why}`, res?.status ?? 0, { cause: e })
    }
    let env
    try {
      env = JSON.parse(raw)
    } catch {
      env = null
    }
    if (env?.error) {
      const retryAfter = Number.parseInt(res.headers.get('retry-after') ?? '', 10) || 0
      throw new ZokaIDError(String(env.error.code || 'error'), String(env.error.message || env.error.code), res.status, { retryAfter })
    }
    if (!res.ok || env === null || typeof env !== 'object' || !('data' in env)) {
      throw new ZokaIDError('bad_answer', `ZOKA ID at ${this.issuer} answered HTTP ${res.status}, not as itself`, res.status)
    }
    return env.data
  }
}

// said is what an error of the socket says, without value-rpc's "vrpc <Code>: ".
function said(err) {
  return String(err?.detail ?? err?.message ?? err)
}

// refusal turns a refusal on the socket into the service API's error: the word its sentence begins with — after
// value-rpc's "function <name>: " — is the code, and status the HTTP status the same answer has there.
function refusal(err, issuer) {
  const text = said(err).replace(/^function [A-Za-z][\w-]*(?:\.[\w-]+)*: /, '')
  const m = /^([a-z_]+): ([\s\S]*)$/.exec(text)
  if (m && m[1] in STATUS) return new ZokaIDError(m[1], m[2], STATUS[m[1]], { retryAfter: RETRY_AFTER[m[1]] ?? 0 })
  switch (err?.code) {
    case UNAUTHENTICATED:
      return new ZokaIDError('unauthorized', text, 401)
    case INVALID_ARGUMENT:
      return new ZokaIDError('invalid_request', text, 400)
    case RESOURCE_EXHAUSTED:
      return new ZokaIDError('rate_limited', text, 429)
    case UNAVAILABLE:
      return new ZokaIDError('unavailable', text, 503)
    case DEADLINE_EXCEEDED:
      return new ZokaIDError('unreachable', `ZOKA ID at ${issuer}: no answer in time`, 0, { cause: err })
  }
  return new ZokaIDError('bad_answer', `ZOKA ID at ${issuer}: ${text}`, 0, { cause: err })
}

// aiModel is an AI provider as ZOKA ID says it, in the kit's words: one of an older ZOKA ID names one model alone.
function aiModel(m) {
  const model = m?.model ?? ''
  const models = Array.isArray(m?.models) ? m.models.map(String) : model ? [model] : []
  return { id: m?.id ?? '', type: m?.type ?? '', name: m?.name ?? '', url: m?.url ?? '', model, models, apiKey: m?.api_key ?? '', version: m?.version ?? '' }
}
