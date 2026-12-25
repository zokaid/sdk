# ZOKA ID SDK

What a product needs to use [ZOKA ID](https://zokaid.com): a Go package, a package for JavaScript and TypeScript
on a server, and a GitHub Action that asks whether a site is up.

The Go package is under the Business Source License 1.1 (`LICENSE`), as value-rpc, which it speaks the service
API's socket with: production use is granted, except offering it to third parties as a hosted or embedded service
that competes with Karagatan LLC's products, and each version is under the MPL 2.0 four years after it is published.
The JavaScript package and the GitHub Action are under the Apache License 2.0 (`LICENSE-APACHE`).

The SDK is written beside ZOKA ID, whose tests run it against the service. Each version of it is published here
from the ZOKA ID release of the same number.

## Go

    go get github.com/zokaid/sdk

```go
import zokaid "github.com/zokaid/sdk"

id := zokaid.New(zokaid.Config{Issuer: "https://zokaid.com", ClientID: "chat-desktop"})
```

It signs a person in, by a redirect or by a code they type on another device. It verifies what ZOKA ID signs,
signs out, and hears ZOKA ID's sign-out. It calls the service API: accounts and their events, people and groups,
invitations, notices, ZOKA ID's health. An asker of ZOKA Proofs asks its questions with it (`Proofs`). It needs Go
1.26 or later. It takes the standard library and, for the service API's socket, value-rpc (`go.arpabet.com/value-rpc`:
the protocol ZOKA ID speaks there, under its own license, the BSL 1.1 — read it in the module). The package's
documentation shows how each call is used.

An application's own staff — its admins, operators, reviewers — can be kept in ZOKA ID's admin console, and
whoever registers one of ZOKA's own applications there is its first. When one of them signs in, the ID token says
their role in `zoka:staff`, which `Claims.Staff` holds; it is empty for anyone else. A change to a
person's role ends their sign-ins to the application by a redirect, and ZOKA ID calls the application's
back-channel sign-out address: the next sign-in carries the new role.

The AI models a product calls can be kept in ZOKA ID too: Claude at Anthropic, OpenAI or an API that speaks
OpenAI's, an Ollama server. ZOKA ID's operator saves each provider in Settings → AI with the models it offers and the
products it is given to. `AIModels` lists the providers given to this product: where each one's API is, the key, and
`Models`, the models the product may choose among; `Model` is the first of them, the one to take when the product
has no reason to choose another. The product calls the model itself, so what it sends never passes through ZOKA ID.
Read them at start, and again when the event stream (`Events`) brings `EventIntegrationChanged`: each save, switch
or delete of a provider is told at once to the products it concerns, and a provider that is switched off, or no
longer given to the product, drops out of the list. Say what was spent with `ReportAIUsage` — the model, the calls,
the tokens in and out —: ZOKA ID adds it up by the day, and its console shows who spends what, in tokens.

The service API is a socket: value-rpc over a WebSocket at `/api/v1/rpc`, opened with the product's key at the
first call that needs it and kept open for the next. Notices (`Notify`, `Withdraw`), the event stream and the AI
models' calls are made on it. ZOKA ID pushes the stream on it: `Watch` keeps it open and hands each event to a
function, and `Events` reads what is there, or waits for the next. `Close` closes the socket: stop `Watch` first —
cancel its context —, and the stream ends at ZOKA ID at once. While ZOKA ID rolls out a
release, a call that meets a server going away, or one of the release before, is made again on a fresh socket, and
`Watch` opens the stream again after the last event it handed. `Watch` returns when ZOKA ID refuses the key —
`unauthorized`: a key it does not know, or one replaced, whose error says when — or the key's scope — `forbidden` —:
asked again, the stream would be refused again. A key replaced in ZOKA ID's console goes on working for a day: put
the new one into the product's settings within it. ZOKA ID's health (`Health`) is asked over HTTP, with
no key. The package's other calls — accounts, people and groups, invitations, a data export's part, an erasure — are
made over HTTP for now.

## JavaScript and TypeScript, on a server

    npm install github:zokaid/sdk#<version>

```js
import { ZokaID } from '@zokaid/sdk'

const zid = new ZokaID({ apiKey: process.env.ZOKAID_KEY }) // the issuer: https://zokaid.com
const { id, state } = await zid.notify({
  account: sub, // the subject the product got at the person's sign-in
  title: 'Your game is in the catalog', // at most 200 characters
  text: 'Players can find it from today.', // at most 2000
  link: 'https://games.example/my/games', // a path of ZOKA ID's portal, or an https address
  dedupeKey: 'listed ' + gameId, // the same key on the same day (UTC) gives back the notice already there
})
await zid.withdraw(sub, id)
const { ok } = await zid.health() // no key needed
const models = await zid.aiModels() // the key needs ai:read: [{ id, type, name, url, model, models, apiKey, version }]
await zid.reportAIUsage(models[0].id, { model: models[0].model, calls: 1, inputTokens: 1200, outputTokens: 340 })
zid.close() // the socket the first call with the key opened
```

It runs on Node 22 or later, Deno or Bun, and has one dependency, `@arpabet/vrpc` (Apache 2.0): the calls with the
key — notices and the AI models — are made on the service API's socket, value-rpc over a WebSocket, opened at the
first of them and kept open — `zid.close()` closes it, and a process that opened one closes it before it ends.
`health()` uses the runtime's fetch. `new ZokaID({ apiKey, socket: false })` is for a checker that asks from
outside, where the dependency is not installed, as the uptime Action does from GitHub's runners: its notices go over
HTTP, which ZOKA ID keeps for what asks from outside, and the AI models are not asked. The types are in
`zokaid.d.ts`. The Go package has the same calls: `Notify`, `Withdraw`, `AIModels`,
`AIModel`, `ReportAIUsage` and `Health`. The JavaScript package does not read the event stream yet: a product on it
reads its AI models again every few minutes (`INTEGRATION_CHANGED` names the event for when it does).

A notice is a row under the person's bell, with the product's name. It is also mailed, but only to people who
chose that on ZOKA ID's Notices page, under *What ZOKA's products tell me*. By default a product may give one
account ten notices a day; past that, `notify` throws a `ZokaIDError` with the code `capped` (in Go, `ErrCapped`).
Every refusal is a `ZokaIDError` that carries ZOKA ID's code and status. When no answer comes at all, the code is
`unreachable`.

## The key

The service API answers ZOKA's own products. ZOKA ID's operator registers a product and gives it a key. For
notices alone, that is a key with the scope `notify:send`. The AI models need the scope `ai:read` — to read them and
to say what was spent on them —, which a key is given on purpose (one given it by its earlier name,
`integrations:read:ai`, has it); ZOKA ID's admin console gives an existing key a scope without making a new key.
Hearing that they changed needs `events:read`, one of the scopes a key has unless it was made with fewer.

The key stays on the product's server. A page, or an app's web view, would hand it to whoever opened it, and a
Capacitor app is a web view. So the JavaScript package refuses a key wherever there is a document. It also sends
the key over https only. Plain http is allowed only to the machine's own address, for tests.

## uptime, the GitHub Action

The action asks an address up to three times, five seconds apart. By default the address is ZOKA ID's health.

- **When the site is down**, the action fails the step. GitHub then tells whoever last changed the workflow's
  schedule, as that person's notification settings say.
- **Given a key and accounts**, the action also gives each account a notice that links to the run. That is one
  notice a day for one address, however often the workflow runs.
- **When ZOKA ID itself is down**, nobody can be told through it, so the failed run is the only notice.
- **It asks over HTTP.** GitHub's runners are outside the product's servers: the action asks ZOKA ID's health and
  gives its notices over HTTP, which ZOKA ID keeps for what asks from outside, and needs nothing installed.

Inputs: `url`, `tries` (default 3), `timeout` (default 10 seconds), `zokaid-key`, `notify` (account ids,
separated by commas or spaces), and `zokaid` (default https://zokaid.com). Outputs: `up`, `status`, `ms`,
`error`.

```yaml
# .github/workflows/uptime.yml
name: uptime
on:
  schedule:
    - cron: "*/15 * * * *"
  workflow_dispatch:
permissions: {}
jobs:
  up:
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - name: ZOKA ID
        uses: zokaid/sdk/uptime@<version>
      - name: the product's own site
        if: ${{ !cancelled() }}
        uses: zokaid/sdk/uptime@<version>
        with:
          url: https://games.example/
          zokaid-key: ${{ secrets.ZOKAID_KEY }}
          notify: ${{ vars.ZOKAID_NOTIFY }}
```

- **The secret and the variable.** The repository's secret `ZOKAID_KEY` holds the key with `notify:send`. Its
  variable `ZOKAID_NOTIFY` holds the ids of the accounts to tell. ZOKA ID's operator reads those ids on the
  console's Accounts page.
- **The address.** A site counts as up only when it answers with a 2xx status. Point `url` at a page that
  answers 200.
- **The schedule.** GitHub starts a scheduled workflow at most every five minutes, and sometimes late.
- **The cost.** In a private repository, each run is billed as at least one minute. A run every 5 minutes comes
  to about 8,640 minutes a month, every 15 minutes to about 2,880, and every 30 minutes to about 1,440. Runs in a
  public repository on GitHub's standard runners are free.
- **An organization that allows only some actions** must allow `zokaid/sdk`.

## Versions

`<version>` above is a tag of this repository, such as `v0.9.0`. Each tag is the SDK as the ZOKA ID release of
the same number has it.

## Tests

    go test ./...
    npm test

These run against stand-ins. ZOKA ID's own suite runs the same calls against ZOKA ID itself, and starts the
action the way GitHub's runner does.
