/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: BUSL-1.1
 *
 */

package zokaid

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

/*
Notices: what one of ZOKA's products tells a person, as a row under the person's bell with the product's
name — a title, a sentence, and a page to open. It is mailed too only to somebody who chose to be mailed what the
products tell them. Notices are given and taken back on the service API's socket (socket.go), which the product's key
opens, with the scope notify:send; a key stays on the product's server.

	id, state, err := zid.Notify(ctx, zokaid.Notice{Account: sub, Title: "Your table is ready", Link: "https://zokagames.com/t/42"})
*/

// Notice is what a product tells a person.
type Notice struct {
	// Account is the person's account: the subject the product got at their sign-in.
	Account string
	// Title is the row under the bell, at most 200 characters; Text a sentence under it, at most 2000.
	Title string
	Text  string
	// Link is what the notice opens: a path of the portal, or an https address — the product's own page.
	Link string
	// DedupeKey makes a notice given again to the account the same day (UTC) the one that is there.
	DedupeKey string
	// Expires is when what the notice says runs out: it is not mailed after that. Zero: it does not run out.
	Expires time.Time
}

// What Notify answers.
const (
	// Given is a notice now under the person's bell.
	Given = "given"
	// Same is a notice given the account today under the same dedupe key: the id is that notice's, and nothing
	// was added.
	Same = "same"
)

// ErrCapped is a notice past the product's notices of the day for the account: counted, not given. The next is
// taken the next day (UTC); the cap is ZOKA ID's setting notices.product-daily-cap.
var ErrCapped = errors.New("this product has given this account its notices of the day")

// Notify puts a notice under a person's bell, and answers its id and Given — or Same (notices.give).
func (c *Client) Notify(ctx context.Context, n Notice) (id, state string, err error) {
	in := wireNotice{Account: n.Account, Title: n.Title, Text: n.Text, Link: n.Link, DedupeKey: n.DedupeKey}
	if !n.Expires.IsZero() {
		in.ExpiresAt = n.Expires.UnixMilli()
	}
	var out wireGiven
	if err := c.call(ctx, "notices.give", in, &out); err != nil {
		var e *Error
		if errors.As(err, &e) && e.Code == "capped" {
			return "", "", ErrCapped
		}
		return "", "", err
	}
	return out.ID, out.State, nil
}

// Withdraw takes the product's own notice back from under the account's bell (notices.withdraw). One taken back
// already, or never given, is an *Error of the code not_found.
func (c *Client) Withdraw(ctx context.Context, account, id string) error {
	return c.call(ctx, "notices.withdraw", wireNoticeRef{Account: account, ID: id}, nil)
}

// wireNotice is a notice as notices.give takes it.
type wireNotice struct {
	Account   string `value:"account,omitempty"`
	Title     string `value:"title,omitempty"`
	Text      string `value:"text,omitempty"`
	Link      string `value:"link,omitempty"`
	DedupeKey string `value:"dedupe_key,omitempty"`
	ExpiresAt int64  `value:"expires_at,omitempty"`
}

// wireGiven is what notices.give answers.
type wireGiven struct {
	ID    string `value:"id,omitempty"`
	State string `value:"state,omitempty"`
}

// wireNoticeRef names a notice for notices.withdraw.
type wireNoticeRef struct {
	Account string `value:"account,omitempty"`
	ID      string `value:"id,omitempty"`
}

// Health is ZOKA ID saying that it can answer: its records are there, and the keys it signs with.
type Health struct {
	OK     bool   `json:"ok"`
	Issuer string `json:"issuer"`
	Keys   int    `json:"keys"`
}

// Health asks whether ZOKA ID can answer, with no key. When it cannot, the error is an *Error of the code
// unavailable (503), or the transport's.
func (c *Client) Health(ctx context.Context) (*Health, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.Issuer+"/api/v1/health", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return nil, &Error{Code: "bad_answer", Description: "ZOKA ID answered " + resp.Status, Status: resp.StatusCode}
	}
	if env.Error != nil {
		return nil, &Error{Code: env.Error.Code, Description: env.Error.Message, Status: resp.StatusCode}
	}
	var h Health
	if err := json.Unmarshal(env.Data, &h); err != nil || !h.OK {
		return nil, &Error{Code: "bad_answer", Description: "ZOKA ID answered " + resp.Status, Status: resp.StatusCode}
	}
	return &h, nil
}
