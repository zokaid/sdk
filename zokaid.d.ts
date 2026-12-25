// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// The types of @zokaid/sdk (zokaid.js beside it, which says what each call does).

export declare const DEFAULT_ISSUER: 'https://zokaid.com'
export declare const GIVEN: 'given'
export declare const SAME: 'same'
export declare const ANTHROPIC: 'anthropic'
export declare const OPENAI: 'openai'
export declare const OLLAMA: 'ollama'
export declare const INTEGRATION_CHANGED: 'integration.changed'
export declare const SOCKET_PATH: '/api/v1/rpc'

export interface Options {
  /** ZOKA ID's address; https://zokaid.com when left out. */
  issuer?: string
  /** The product's key (pid_…), with the scope notify:send for notices, integrations:read:ai for the AI models and what was spent on them. It stays on the product's server. */
  apiKey?: string
  /** Milliseconds a call may take; 10 000 when left out. */
  timeout?: number
  /** Another fetch than the runtime's. */
  fetch?: typeof globalThis.fetch
  /** Stands in for @arpabet/vrpc's createClient, which the service API's socket is opened with — in tests. */
  createClient?: (options: { url: string; auth: string; resume: boolean; reconnect: boolean; connectTimeoutMs: number; timeoutMs: number }) => unknown
  /** false: for a checker that asks from outside, where the kit's dependency is not installed — the uptime Action on GitHub's runners. Notices then go over HTTP, which ZOKA ID keeps for what asks from outside, and no socket is opened; the AI models are on the socket alone. A product's own server leaves it out. */
  socket?: boolean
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

export interface AIModel {
  /** The provider's id in ZOKA ID: aiModel(id) reads it again, reportAIUsage(id, …) says what was spent on it. */
  id: string
  /** anthropic: Anthropic's Messages API, the key in x-api-key. openai: an OpenAI API, the key as the bearer. ollama: Ollama's own API. */
  type: 'anthropic' | 'openai' | 'ollama'
  /** What ZOKA's admins called it. */
  name: string
  /** The base address the provider's own SDK takes: https://api.anthropic.com, https://api.openai.com/v1, http://ollama.ollama.svc.cluster.local:11434. */
  url: string
  /** The first of models: the one to take when there is no reason to choose another. */
  model: string
  /** The models the product may choose among: claude-sonnet-5-5, gpt-4o-mini, llama3.2:3b. */
  models: string[]
  /** The provider's key; '' where the API asks for none. It stays on the product's server. */
  apiKey: string
  /** Changes whenever the provider's settings do. */
  version: string
}

export interface AIUsage {
  /** One of the provider's models. */
  model: string
  /** The calls since it was last said; 1 when left out. */
  calls?: number
  inputTokens?: number
  outputTokens?: number
}

export declare class ZokaIDError extends Error {
  /** ZOKA ID's code — invalid_request, unauthorized, forbidden, not_found, capped, rate_limited, unavailable — or the kit's: unreachable, bad_answer. */
  readonly code: string
  /** The HTTP status; 0 when there was no answer. */
  readonly status: number
  /** The seconds ZOKA ID says to wait (a 429: capped, an hour; rate_limited, ten seconds), else 0. */
  readonly retryAfter: number
  constructor(code: string, message: string, status?: number, more?: { retryAfter?: number; cause?: unknown })
}

export declare class ZokaID {
  readonly issuer: string
  readonly timeout: number
  constructor(options?: Options)
  /** Whether ZOKA ID can answer, with no key. Throws unavailable (503) or unreachable when it cannot. */
  health(): Promise<Health>
  /** Puts a notice under a person's bell. Throws capped (429) past the product's notices of the day for the account. On the service API's socket. */
  notify(notice: Notice): Promise<Given>
  /** Takes the product's own notice back. Throws not_found when it is not there. On the service API's socket. */
  withdraw(account: string, id: string): Promise<void>
  /** The AI providers ZOKA ID gives this product, each with its models — none is an empty list. The key needs the scope integrations:read:ai. On the service API's socket. */
  aiModels(): Promise<AIModel[]>
  /** One AI provider by its id. Throws not_found when it is not there or is switched off, forbidden when it is not given to this product. On the service API's socket. */
  aiModel(id: string): Promise<AIModel>
  /** Says what the product spent on a model of a provider given to it, since it last said. Throws invalid_request for a model the provider does not offer, not_found for a provider that is not there. On the service API's socket. */
  reportAIUsage(id: string, usage: AIUsage): Promise<void>
  /** Closes the service API's socket, when a call opened it; a call after opens another. */
  close(): void
}
