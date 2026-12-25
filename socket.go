/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: BUSL-1.1
 *
 */

package zokaid

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.arpabet.com/value"
	"go.arpabet.com/value-rpc/valueclient"
	"go.arpabet.com/value-rpc/valuerpc"
)

/*
The service API's socket: value-rpc over a WebSocket at the issuer's /api/v1/rpc — wss:// —, opened with the
product's key as its credential and kept open for the calls after it. It is the service API: notices are given and
taken back on it, the event stream is pushed on it, the AI models are read on it, and what was spent on them is said
on it. It opens at the first call that needs it; Close closes it, and a call after Close opens another. ZOKA ID's
health is asked over HTTP, with no key (Health).

ZOKA ID's releases roll out replica by replica, and nobody is to notice. A replica that goes refuses a call before it
makes it, and ends the event stream; a replica of an older release does not open the socket, or does not know a call.
In each case nothing was made: the call is made again on a fresh socket, which the Gateway opens at another replica —
a few times, over some seconds —, and Watch opens the stream again after the last id it was given. A call that failed
any other way is not made again: that is the product's to decide.

A refusal is an *Error, as the service API's over HTTP: its Code is the word ZOKA ID's answer begins with —
unauthorized, forbidden, not_found, invalid_request, capped, rate_limited, unavailable — and Status the HTTP status the
same answer has there.
*/

// SocketPath is where the service API's socket is, under the issuer.
const SocketPath = "/api/v1/rpc"

// statusOf: the HTTP status of the service API's answer that says the same.
var statusOf = map[string]int{"unauthorized": 401, "forbidden": 403, "not_found": 404, "invalid_request": 400, "capped": 429,
	"rate_limited": 429, "unavailable": 503, "internal": 500}

// socketTimeout is how long a call on the socket may take, and the opening of a stream; a stream runs for as long as
// it is read. A test shortens it.
var socketTimeout = 20 * time.Second

// socket is the socket the next call is made on: the one that is open, or a new one.
func (c *Client) socket() (valueclient.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sock != nil {
		return c.sock, nil
	}
	if c.cfg.APIKey == "" {
		return nil, errors.New("zokaid: this call needs the application's key (Config.APIKey)")
	}
	u, err := url.Parse(c.cfg.Issuer)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("zokaid: the issuer %q is no address", c.cfg.Issuer)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("zokaid: the issuer %q is no address of https", c.cfg.Issuer)
	}
	u.Path = strings.TrimRight(u.Path, "/") + SocketPath
	cli := valueclient.NewWebSocketClient(u.String(), valueclient.WithDialTimeout(10*time.Second), valueclient.WithTimeout(socketTimeout.Milliseconds()))
	cli.SetCredential(value.Utf8(c.cfg.APIKey))
	c.sock = cli
	return cli, nil
}

// retire sends the next calls to a fresh socket. The calls that run on this one are answered — a replica that drains
// answers them —, and it is closed after; now, when nothing ran on it.
func (c *Client) retire(cli valueclient.Client, now bool) {
	c.mu.Lock()
	if c.sock == cli {
		c.sock = nil
	}
	c.mu.Unlock()
	if now {
		_ = cli.Close()
		return
	}
	time.AfterFunc(20*time.Second, func() { _ = cli.Close() })
}

// Close closes the service API's socket, when one is open. A stream that Events or Watch stopped reading just before
// is ended at ZOKA ID first: Close lets that leave, a twentieth of a second at most.
func (c *Client) Close() error {
	c.mu.Lock()
	cli, ended := c.sock, c.ended
	c.sock = nil
	c.mu.Unlock()
	if cli == nil {
		return nil
	}
	if d := streamEnding - time.Since(ended); d > 0 {
		time.Sleep(d)
	}
	return cli.Close()
}

// streamEnding is how long a stream's end, which the socket sends soon, is given before Close closes the socket.
const streamEnding = 50 * time.Millisecond

// call makes a call on the socket: args is a struct with value tags, and out, when not nil, takes the answer.
func (c *Client) call(ctx context.Context, name string, args, out any) error {
	in, err := value.Marshal(args)
	if err != nil {
		return err
	}
	var res value.Value
	if err := c.try(ctx, func(cli valueclient.Client) (err error) {
		res, err = cli.CallFunction(ctx, name, in)
		return err
	}); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return value.Unmarshal(res, out)
}

// stream opens a stream that the socket pushes, with the tries of a call: its values, for as long as ctx lives and the
// replica sends them, and the socket it is on — which one that ended before ctx did is put aside from. end is called
// when the stream is no longer read, and it has not ended: ZOKA ID ends it at once, and not with the socket — a replica
// keeps a socket that went for some minutes, for it to come back.
func (c *Client) stream(ctx context.Context, name string, args any) (<-chan value.Value, valueclient.Client, func(), error) {
	in, err := value.Marshal(args)
	if err != nil {
		return nil, nil, nil, err
	}
	var ch <-chan value.Value
	var on valueclient.Client
	var id int64
	if err := c.try(ctx, func(cli valueclient.Client) (err error) {
		ch, id, err = cli.GetStream(ctx, name, in, 8)
		on = cli
		return err
	}); err != nil {
		return nil, nil, nil, err
	}
	end := func() {
		on.CancelRequest(id)
		c.mu.Lock()
		c.ended = time.Now()
		c.mu.Unlock()
	}
	return ch, on, end, nil
}

// try makes fn on the socket — a call, or the opening of a stream — and makes it again on a fresh socket when nothing
// was made: a replica that goes, or one of an older release, which has no socket or does not know the call.
func (c *Client) try(ctx context.Context, fn func(valueclient.Client) error) error {
	for again := 0; ; again++ {
		cli, err := c.socket()
		if err != nil {
			return err
		}
		var wait time.Duration
		if err := cli.ConnectContext(ctx); err != nil {
			var refused *valuerpc.Error
			switch {
			case errors.As(err, &refused) && refused.Code == valuerpc.CodeUnauthenticated:
				c.retire(cli, true)
				return &Error{Code: "unauthorized", Description: "ZOKA ID did not open the socket for this key: it is not known, or it is not a key of the family's products", Status: 401}
			case ctx.Err() != nil:
				c.retire(cli, true)
				return ctx.Err()
			case again < 4:
				// nothing reached ZOKA ID: a replica that goes, or one of an older release, which has no socket
				c.retire(cli, true)
				wait = 500 * time.Millisecond << again // half a second, then one, two and four: the roll of a replica
			default:
				c.retire(cli, true)
				return fmt.Errorf("zokaid: the service API's socket: %w", err)
			}
		} else if err := fn(cli); err != nil {
			var refused *valuerpc.Error
			coded := errors.As(err, &refused)
			switch {
			case coded && refused.Code == valuerpc.CodeUnavailable && strings.Contains(refused.Message, "draining:") && again < 3:
				c.retire(cli, false)
				wait = 200 * time.Millisecond * time.Duration(again+1)
			case coded && refused.Code == valuerpc.CodeNotFound && strings.Contains(refused.Message, "function not found") && again < 4:
				c.retire(cli, false)
				wait = 500 * time.Millisecond << again
			default:
				if code := valuerpc.CodeOf(err); code == valuerpc.CodeDeadlineExceeded || code == valuerpc.CodeUnavailable || !coded {
					c.retire(cli, false)
				}
				return answer(err)
			}
		} else {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// answer turns a refusal on the socket into the service API's *Error: the word its sentence begins with — after
// value-rpc's "function <name>: ", or "out stream <name>: " for a stream refused as it opens — is the code.
func answer(err error) error {
	var refused *valuerpc.Error
	if !errors.As(err, &refused) {
		return fmt.Errorf("zokaid: the service API's socket: %w", err)
	}
	said := refused.Message
	for _, kind := range []string{"function ", "out stream ", "in stream ", "chat "} {
		if strings.HasPrefix(said, kind) {
			if _, rest, ok := strings.Cut(said, ": "); ok {
				said = rest
			}
			break
		}
	}
	if word, rest, ok := strings.Cut(said, ": "); ok {
		if status, known := statusOf[word]; known {
			return &Error{Code: word, Description: rest, Status: status}
		}
	}
	switch refused.Code {
	case valuerpc.CodeUnauthenticated:
		return &Error{Code: "unauthorized", Description: said, Status: 401}
	case valuerpc.CodeInvalidArgument:
		return &Error{Code: "invalid_request", Description: said, Status: 400}
	case valuerpc.CodeResourceExhausted:
		return &Error{Code: "rate_limited", Description: said, Status: 429}
	case valuerpc.CodeUnavailable, valuerpc.CodeDeadlineExceeded:
		return &Error{Code: "unavailable", Description: said, Status: 503}
	}
	return &Error{Code: "error", Description: said}
}
