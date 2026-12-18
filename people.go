/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: Apache-2.0
 *
 */

package zokaid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

/*
People: how one of ZOKA's products finds people for the person who uses it, asks whether one
account may reach another, reads the groups a person is in, invites somebody to something of its own, and
honours the blocks people set once for all of ZOKA's products.

Two kinds of call. What a person's app does for that person — a search, the person's groups — carries the
person's access token, asked for with the scopes "people" and "groups". What the product does on its own
account — a check, an invitation, the blocks — carries the product's key.

Everything here keeps the rules of ZOKA ID's own search: a person is found as they ticked, nobody by that name
and somebody who is not to be found are the same empty answer, and every searcher has a budget.
*/

// ErrNobody is the answer for a handle nobody is to be found by: nobody holds it, or whoever does is not to be
// found by the person who asked.
var ErrNobody = errors.New("nobody to be found by that handle")

// ErrBudget is a person who looked too much in a short time, or invited too many people in a day: try later.
var ErrBudget = errors.New("that is enough for now; try again later")

// ErrBusy is a lookup that was refused for the moment because too many run beside it, for the person or from
// their network: nothing was spent, and the same call is good again in a second.
var ErrBusy = errors.New("many lookups run at the same moment; send it again in a second")

// Where a search looks.
const (
	Everyone = "everyone"
	MyOrg    = "org"
	MyGroups = "groups"
)

// What People.May asks about.
const (
	Find   = "find"
	Invite = "invite"
	Share  = "share"
)

// Person is somebody a search found: what a card shows, and the subject the product keys its own data by.
type Person struct {
	Sub      string   `json:"sub"`
	Org      string   `json:"org"`
	Name     string   `json:"name"`
	Username string   `json:"username"`
	Handle   string   `json:"handle"` // @alice, or jane@lakes
	OrgName  string   `json:"org_name"`
	Mark     string   `json:"mark"` // "verified", "verified-person", or nothing
	Badges   []string `json:"badges"`
}

// person makes a call for the person whose access token it is.
func (c *Client) person(ctx context.Context, accessToken, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.Issuer+"/api/v1"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	var env apiEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return &Error{Code: "bad_answer", Description: "ZOKA ID answered " + resp.Status, Status: resp.StatusCode}
	}
	if env.Error != nil {
		return people(&Error{Code: env.Error.Code, Description: env.Error.Message, Status: resp.StatusCode})
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

// people turns the answers every product handles the same way into the kit's own errors.
func people(err error) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	switch {
	case e.Status == http.StatusTooManyRequests && e.Code == "busy":
		return ErrBusy
	case e.Status == http.StatusTooManyRequests:
		return ErrBudget
	case e.Status == http.StatusUnauthorized:
		return ErrGone
	}
	return err
}

// SearchPeople looks for people for the person whose access token it is: among everyone, in the person's
// organization, or among the members of the person's groups. An empty answer is nobody — or somebody who is not
// to be found.
func (c *Client) SearchPeople(ctx context.Context, accessToken, q, scope string) ([]Person, error) {
	v := url.Values{"q": {q}}
	if scope != "" {
		v.Set("scope", scope)
	}
	var out struct {
		People []Person `json:"people"`
	}
	if err := c.person(ctx, accessToken, "/people:search?"+v.Encode(), &out); err != nil {
		return nil, err
	}
	return out.People, nil
}

// Group is a family or a group a person is in.
type Group struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // family | group
	Name    string `json:"name"`
	Role    string `json:"role"`
	Members int    `json:"members"`
}

// GroupMember is a member of a group, as another member's product reads them.
type GroupMember struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Since    int64  `json:"since"`
}

// Groups lists the families and groups the person is in. A product keeps a group's id and asks here for who
// is in it: it never copies a membership.
func (c *Client) Groups(ctx context.Context, accessToken, sub string) ([]Group, error) {
	var out struct {
		Groups []Group `json:"groups"`
	}
	if err := c.person(ctx, accessToken, "/accounts/"+url.PathEscape(sub)+"/groups", &out); err != nil {
		return nil, err
	}
	return out.Groups, nil
}

// GroupMembers lists the members of a group the person is in. A group the person is not in is no group.
func (c *Client) GroupMembers(ctx context.Context, accessToken, group string) (Group, []GroupMember, error) {
	var out struct {
		Group   Group         `json:"group"`
		Members []GroupMember `json:"members"`
	}
	if err := c.person(ctx, accessToken, "/groups/"+url.PathEscape(group)+"/members", &out); err != nil {
		return Group{}, nil, err
	}
	return out.Group, out.Members, nil
}

// Lookup resolves a handle a person typed — @alice, jane@lakes — to the account behind it, for the person as.
// ErrNobody for a handle nobody is to be found by. It counts against that person's budget of lookups.
func (c *Client) Lookup(ctx context.Context, as, handle string) (*Person, error) {
	var out struct {
		ID     string `json:"id"`
		Org    string `json:"org"`
		Handle string `json:"handle"`
		Name   string `json:"name"`
	}
	v := url.Values{"as": {as}, "handle": {handle}}
	if err := c.api(ctx, http.MethodGet, "/accounts:lookup?"+v.Encode(), nil, "", &out); err != nil {
		var e *Error
		if errors.As(err, &e) && e.Status == http.StatusNotFound {
			return nil, ErrNobody
		}
		return nil, people(err)
	}
	return &Person{Sub: out.ID, Org: out.Org, Handle: out.Handle, Name: out.Name}, nil
}

// May asks whether one account may find, invite or share with another: neither is banned, neither keeps the
// other away, and their organizations let them reach each other. It answers yes or no, and never why.
func (c *Client) May(ctx context.Context, from, to, action string) (bool, error) {
	body, _ := json.Marshal(map[string]string{"from": from, "to": to, "action": action})
	var out struct {
		Allowed bool `json:"allowed"`
	}
	if err := c.api(ctx, http.MethodPost, "/people:check", bytes.NewReader(body), "application/json", &out); err != nil {
		return false, err
	}
	return out.Allowed, nil
}

// Blocks lists whom an account keeps away, for a product that honours the blocks people set in ZOKA ID: the subjects.
func (c *Client) Blocks(ctx context.Context, sub string) ([]string, error) {
	var out struct {
		Blocks []struct {
			Sub string `json:"sub"`
		} `json:"blocks"`
	}
	if err := c.api(ctx, http.MethodGet, "/accounts/"+url.PathEscape(sub)+"/blocks", nil, "", &out); err != nil {
		return nil, err
	}
	subs := make([]string, 0, len(out.Blocks))
	for _, b := range out.Blocks {
		subs = append(subs, b.Sub)
	}
	return subs, nil
}

// NewInvitation is an invitation to something in the product: who invites, whom — exactly one of ToSub,
// ToHandle and ToEmail —, the product's own reference for what it is to, and what the person reads.
type NewInvitation struct {
	From     string
	ToSub    string
	ToHandle string
	ToEmail  string
	Ref      string
	Title    string
	Note     string
}

// Invitation is what became of an invitation the product made. The product is told nothing of whoever is
// behind a handle or an address until the invitation is accepted: an invitation to nobody reads "open" until
// it runs out.
type Invitation struct {
	ID         string `json:"id"`
	Ref        string `json:"ref"`
	State      string `json:"state"` // open | accepted | declined | withdrawn | expired
	From       string `json:"from"`
	AcceptedBy string `json:"accepted_by"`
	At         int64  `json:"at"`
	ExpiresAt  int64  `json:"expires_at"`
}

// Invite makes an invitation and has ZOKA ID deliver it — into the person's portal, or by mail to an address
// whose owner may have no account yet. The acceptance comes back on the events, as invitation.accepted with the
// reference in data["ref"] and the account in Sub. Asked again for the same person and the same reference, it
// is the same invitation.
func (c *Client) Invite(ctx context.Context, in NewInvitation) (*Invitation, error) {
	body, _ := json.Marshal(map[string]any{"from": in.From, "ref": in.Ref, "title": in.Title, "note": in.Note,
		"to": map[string]string{"sub": in.ToSub, "handle": in.ToHandle, "email": in.ToEmail}})
	var out Invitation
	if err := c.api(ctx, http.MethodPost, "/invitations", bytes.NewReader(body), "application/json", &out); err != nil {
		return nil, people(err)
	}
	return &out, nil
}

// InvitationState reads what became of an invitation the product made.
func (c *Client) InvitationState(ctx context.Context, id string) (*Invitation, error) {
	var out Invitation
	if err := c.api(ctx, http.MethodGet, "/invitations/"+url.PathEscape(id), nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WithdrawInvitation takes an invitation the product made back.
func (c *Client) WithdrawInvitation(ctx context.Context, id string) error {
	return c.api(ctx, http.MethodDelete, "/invitations/"+url.PathEscape(id), nil, "", nil)
}
