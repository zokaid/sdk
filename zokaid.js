// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// @zokaid/sdk — what a JavaScript or TypeScript product needs of ZOKA ID's service API, on its own server: give a
// person a notice under their bell and take it back, and ask whether ZOKA ID is up. The SDK's Go package
// (github.com/zokaid/sdk) has the same calls. No dependencies: the runtime's fetch — Node 20 or later, Deno, Bun, a
// worker.
//
// A product's key stays on its server. A page or an app's web view — a Capacitor app is one — would hand it to
// whoever opened it: the kit refuses a key where there is a document. And it goes over https alone: a key for an
// issuer of plain http — but this machine's own, for tests — is refused before anything is sent.

export const DEFAULT_ISSUER = 'https://zokaid.com'

// What notify answers in state.
export const GIVEN = 'given' // the notice is under the person's bell
export const SAME = 'same' // given today (UTC) under the same dedupeKey: the id is that notice's, and nothing was added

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
  // the scope notify:send; timeout the milliseconds a call may take.
  constructor({ issuer = DEFAULT_ISSUER, apiKey = '', timeout = 10_000, fetch = globalThis.fetch } = {}) {
    if (apiKey && typeof document !== 'undefined') {
      throw new Error("zokaid: a product's key stays on its server — this runs where there is a document, a page or an app's web view, which would hand the key to whoever opened it")
    }
    if (typeof fetch !== 'function') throw new Error('zokaid: no fetch here — Node 20 or later, or pass one')
    this.issuer = String(issuer).replace(/\/+$/, '')
    if (apiKey && !/^https:\/\//i.test(this.issuer) && !/^http:\/\/(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/i.test(this.issuer)) {
      throw new Error(`zokaid: a product's key goes to ZOKA ID over https, not to ${this.issuer}`)
    }
    this.timeout = timeout
    this.#key = apiKey
    this.#fetch = fetch
  }

  #key
  #fetch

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
  notify({ account, title, text = '', link = '', dedupeKey = '', expiresAt } = {}) {
    const body = { account, title, text, link, dedupe_key: dedupeKey }
    if (expiresAt !== undefined && expiresAt !== null) body.expires_at = expiresAt instanceof Date ? expiresAt.getTime() : Number(expiresAt)
    return this.#call('POST', '/api/v1/notifications', body, true)
  }

  // withdraw takes the product's own notice back from under the account's bell. One taken back already, or never
  // given, throws not_found (404).
  async withdraw(account, id) {
    await this.#call('DELETE', '/api/v1/notifications/' + encodeURIComponent(id) + '?account=' + encodeURIComponent(account), undefined, true)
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
