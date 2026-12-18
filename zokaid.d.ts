// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The types of @zokaid/sdk (zokaid.js beside it, which says what each call does).

export declare const DEFAULT_ISSUER: 'https://zokaid.com'
export declare const GIVEN: 'given'
export declare const SAME: 'same'

export interface Options {
  /** ZOKA ID's address; https://zokaid.com when left out. */
  issuer?: string
  /** The product's key (pid_…), with the scope notify:send for notices. It stays on the product's server. */
  apiKey?: string
  /** Milliseconds a call may take; 10 000 when left out. */
  timeout?: number
  /** Another fetch than the runtime's. */
  fetch?: typeof globalThis.fetch
}

export interface Notice {
  /** The person's account: the subject the product got at their sign-in. */
  account: string
  /** The row under the bell, at most 200 characters. */
  title: string
  /** A sentence under it, at most 2000 characters. */
  text?: string
  /** What it opens: a path of the portal, or an https address of the product's own. */
  link?: string
  /** Given again to the account the same day (UTC), it is the notice that is there. */
  dedupeKey?: string
  /** When what it says runs out — a Date or milliseconds: it is not mailed after that. */
  expiresAt?: Date | number
}

export interface Given {
  id: string
  state: 'given' | 'same'
}

export interface Health {
  ok: true
  issuer: string
  keys: number
}

export declare class ZokaIDError extends Error {
  /** ZOKA ID's code — invalid_request, unauthorized, forbidden, not_found, capped, rate_limited, unavailable — or the kit's: unreachable, bad_answer. */
  readonly code: string
  /** The HTTP status; 0 when there was no answer. */
  readonly status: number
  /** The seconds ZOKA ID said to wait (a 429), else 0. */
  readonly retryAfter: number
  constructor(code: string, message: string, status?: number, more?: { retryAfter?: number; cause?: unknown })
}

export declare class ZokaID {
  readonly issuer: string
  readonly timeout: number
  constructor(options?: Options)
  /** Whether ZOKA ID can answer, with no key. Throws unavailable (503) or unreachable when it cannot. */
  health(): Promise<Health>
  /** Puts a notice under a person's bell. Throws capped (429) past the product's notices of the day for the account. */
  notify(notice: Notice): Promise<Given>
  /** Takes the product's own notice back. Throws not_found when it is not there. */
  withdraw(account: string, id: string): Promise<void>
}
