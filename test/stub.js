// Copyright 2026-present Karagatan LLC.
// SPDX-License-Identifier: Apache-2.0
//
// A stand-in for ZOKA ID and for a site, on 127.0.0.1: each request is kept, and answered by the route the test
// gives — (req, body) => [status, headers, body] — or with 404.
import { createServer } from 'node:http'

export async function stub(route) {
  const seen = []
  const server = createServer((req, res) => {
    let body = ''
    req.on('data', (chunk) => (body += chunk))
    req.on('end', () => {
      seen.push({ method: req.method, url: req.url, headers: req.headers, body })
      const answer = route(req, body)
      if (answer === 'never') return // no answer at all
      const [status, headers, out] = answer ?? [404, {}, '']
      res.writeHead(status, headers)
      res.end(typeof out === 'string' ? out : JSON.stringify(out))
    })
  })
  await new Promise((done) => server.listen(0, '127.0.0.1', done))
  const origin = `http://127.0.0.1:${server.address().port}`
  return {
    origin,
    seen,
    close: () => {
      server.closeAllConnections()
      return new Promise((done) => server.close(done))
    },
  }
}

// closedPort is an address where nothing listens.
export async function closedPort() {
  const server = createServer()
  await new Promise((done) => server.listen(0, '127.0.0.1', done))
  const port = server.address().port
  await new Promise((done) => server.close(done))
  return `http://127.0.0.1:${port}`
}

export const json = (status, value, headers = {}) => [status, { 'content-type': 'application/json', ...headers }, value]
