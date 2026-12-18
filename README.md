# ZOKA ID SDK

What a product needs to use [ZOKA ID](https://zokaid.com): a Go package, a package for JavaScript and TypeScript
on a server, and a GitHub Action that asks whether a site is up. Under the Apache License 2.0 (`LICENSE`).

The SDK is written beside ZOKA ID, whose tests run it against the service. Each version of it comes with the ZOKA
ID release of the same number, and is published here once that release runs.

## Go

    go get github.com/zokaid/sdk

```go
import zokaid "github.com/zokaid/sdk"

id := zokaid.New(zokaid.Config{Issuer: "https://zokaid.com", ClientID: "chat-desktop"})
```

It signs a person in, by a redirect or by a code they type on another device. It verifies what ZOKA ID signs,
signs out, and hears ZOKA ID's sign-out. It calls the service API: accounts and their events, people and groups,
invitations, notices, ZOKA ID's health. An asker of ZOKA Proofs asks its questions with it (`Proofs`). It needs Go
1.26 or later and nothing but the standard library. The package's documentation shows how each call is used.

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
```

It has no dependencies. It uses the runtime's fetch, so it runs on Node 20 or later, Deno, Bun or a worker. The
types are in `zokaid.d.ts`. The Go package has the same calls: `Notify`, `Withdraw` and `Health`.

A notice is a row under the person's bell, with the product's name. It is also mailed, but only to people who
chose that on ZOKA ID's Notices page, under *What ZOKA's products tell me*. By default a product may give one
account ten notices a day; past that, `notify` throws a `ZokaIDError` with the code `capped` (in Go, `ErrCapped`).
Every refusal is a `ZokaIDError` that carries ZOKA ID's code and status. When no answer comes at all, the code is
`unreachable`.

## The key

The service API answers ZOKA's own products. ZOKA ID's operator registers a product and gives it a key. For
notices alone, that is a key with the scope `notify:send`.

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
