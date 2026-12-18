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
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

/*
ZOKA Proofs for an asker: ask a question about a person — 21 or older, lives in Nevada — and get a yes
that shows nothing else.

	id := zokaid.New(zokaid.Config{Issuer: "https://zokaid.com", ClientID: "shop", APIKey: key})

	// ask: show req.URL as a link or a QR, and req.Code for somebody who types
	req, _ := id.Proofs().Request(ctx, zokaid.ProofRequest{Questions: []string{"age_over_21", "resident_of_US-NV"}, ReturnURL: back})
	// when the person comes back — or by asking again:
	proof, err := id.Proofs().Wait(ctx, req)
	if err == nil && proof.Has("age_over_21") { … }

A proof only says yes. A person who declined, a person for whom the answer is no and a person ZOKA knows
nothing about all answer ErrProofDeclined: there is nothing to tell them apart, by design. Every yes says how
well ZOKA knows it — proof.Assurance("age_over_21") is "stated", "observed", "verified".

What comes back is a signed answer. It is not a zero-knowledge proof: ZOKA ID sees which asker asked.
*/
type Proofs struct{ c *Client }

// Proofs is the proofs API as this application.
func (c *Client) Proofs() *Proofs { return &Proofs{c: c} }

// What reading a request answers while there is no proof to read.
var (
	ErrProofPending  = errors.New("the person has not answered yet")
	ErrProofDeclined = errors.New("not proven: the person declined, or there was no yes to give")
	ErrProofExpired  = errors.New("the request has expired; ask again")
	// ErrProofInvalid is a proof that does not verify, was used before, or was made for somebody else.
	ErrProofInvalid = errors.New("the proof is not valid")
)

// ProofRequest is what an asker asks.
type ProofRequest struct {
	// Questions as the catalogue writes them: "age_over_21", "resident_of_US-NV", "unique_here". Up to eight.
	Questions []string
	// Purpose is the sentence the person reads as this application's own words. Optional when the
	// registration has one.
	Purpose string
	// Nonce ties the proof to this request; one is made when it is empty.
	Nonce string
	// ReturnURL is where the person's browser comes back to: an address of the application's registration.
	ReturnURL string
	// MinAssurance is the least assurance accepted, per question; "*" stands for every question.
	MinAssurance map[string]string
	// Sandbox names one of the sandbox's made-up accounts to answer from: nobody is asked, nothing is counted.
	Sandbox string
}

// ProofStarted is a request that waits for its person.
type ProofStarted struct {
	ID        string `json:"id"`   // the asker's alone: what the answer is read with
	URL       string `json:"url"`  // what the person opens: a link, a QR's content
	Code      string `json:"code"` // what the person types at ZOKA ID instead
	ExpiresIn int    `json:"expires_in"`
	Sandbox   string `json:"sandbox"`
	Nonce     string `json:"-"`
	At        time.Time
}

// Proven is one question answered yes, and how well ZOKA knows it.
type Proven struct {
	Q         string `json:"q"`
	Assurance string `json:"assurance"`
}

// Proof is what a signed answer says.
type Proof struct {
	Proven []Proven
	Level  string // "A": a signed answer
	// Subject is this application's own name for the account — only when unique_here was asked and proven.
	Subject string
	// Sandbox: the answer is about a made-up account.
	Sandbox bool
	// Token is the signed answer itself.
	Token string
}

// Has tells whether a question was answered yes.
func (p Proof) Has(question string) bool { return p.Assurance(question) != "" }

// Assurance is how well ZOKA knows a yes; empty when the question is not proven.
func (p Proof) Assurance(question string) string {
	for _, a := range p.Proven {
		if a.Q == question {
			return a.Assurance
		}
	}
	return ""
}

func (p *Proofs) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return p.c.rest(ctx, http.MethodPost, "/proofs/v1"+path, bytes.NewReader(body), "application/json", out)
}

// Request asks: it returns what to show the person and the id the answer is read with.
func (p *Proofs) Request(ctx context.Context, r ProofRequest) (*ProofStarted, error) {
	if r.Nonce == "" {
		r.Nonce = NewState()
	}
	in := map[string]any{"questions": r.Questions, "nonce": r.Nonce}
	if r.Purpose != "" {
		in["purpose"] = r.Purpose
	}
	if r.ReturnURL != "" {
		in["return_url"] = r.ReturnURL
	}
	if len(r.MinAssurance) > 0 {
		in["min_assurance"] = r.MinAssurance
	}
	if r.Sandbox != "" {
		in["sandbox"] = r.Sandbox
	}
	var out ProofStarted
	if err := p.post(ctx, "/requests", in, &out); err != nil {
		return nil, err
	}
	out.Nonce, out.At = r.Nonce, time.Now()
	return &out, nil
}

// Get reads a request once: the proof when the person approved, and otherwise why there is none yet. The
// signed answer is checked here — its signature, that it was made for this application, and its nonce.
func (p *Proofs) Get(ctx context.Context, req *ProofStarted) (*Proof, error) {
	var out struct {
		State string `json:"state"`
		Proof string `json:"proof"`
	}
	err := p.c.rest(ctx, http.MethodGet, "/proofs/v1/requests/"+url.PathEscape(req.ID), nil, "", &out)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound {
		return nil, ErrProofExpired
	}
	if err != nil {
		return nil, err
	}
	switch out.State {
	case "waiting":
		return nil, ErrProofPending
	case "declined":
		return nil, ErrProofDeclined
	case "proven":
		return p.Check(ctx, out.Proof, req.Nonce)
	}
	return nil, ErrProofExpired
}

// Wait asks again every two seconds until the person answered, the request ran out, or ctx ended.
func (p *Proofs) Wait(ctx context.Context, req *ProofStarted) (*Proof, error) {
	for {
		proof, err := p.Get(ctx, req)
		if !errors.Is(err, ErrProofPending) {
			return proof, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// proofClaims are what a signed answer holds.
type proofClaims struct {
	Issuer   string   `json:"iss"`
	Audience string   `json:"aud"`
	Nonce    string   `json:"nonce"`
	Expires  int64    `json:"exp"`
	Level    string   `json:"level"`
	Proven   []Proven `json:"proven"`
	Subject  string   `json:"sub"`
	Sandbox  bool     `json:"sandbox"`
}

// Check verifies a signed answer here, without a call: the signature against ZOKA ID's published keys, the
// issuer, that it was made for this application, that it has not run out, and the nonce it was asked with. It
// does not mark the proof used — Verify does.
func (p *Proofs) Check(ctx context.Context, token, nonce string) (*Proof, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrProofInvalid
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	hb, err := b64.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &header) != nil || header.Alg != "ES256" || header.Typ != "zoka-proof+jwt" {
		return nil, ErrProofInvalid
	}
	pub, err := p.c.key(ctx, header.Kid)
	if errors.Is(err, ErrToken) {
		return nil, ErrProofInvalid
	}
	if err != nil {
		return nil, err
	}
	key, ok := pub.(*ecdsa.PublicKey)
	sig, err := b64.DecodeString(parts[2])
	if !ok || err != nil || len(sig) != 64 {
		return nil, ErrProofInvalid
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, ErrProofInvalid
	}
	var cl proofClaims
	body, err := b64.DecodeString(parts[1])
	if err != nil || json.Unmarshal(body, &cl) != nil {
		return nil, ErrProofInvalid
	}
	if cl.Issuer != p.c.cfg.Issuer || cl.Audience != p.c.cfg.ClientID || cl.Expires <= time.Now().Unix()-30 || cl.Nonce != nonce {
		return nil, ErrProofInvalid
	}
	// An answer about a made-up account decides nothing unless the application said it is testing.
	if cl.Sandbox && !p.c.cfg.Sandbox {
		return nil, ErrProofInvalid
	}
	return &Proof{Proven: cl.Proven, Level: cl.Level, Subject: cl.Subject, Sandbox: cl.Sandbox, Token: token}, nil
}

type verdict struct {
	Valid   bool     `json:"valid"`
	Reason  string   `json:"reason"`
	Proven  []Proven `json:"proven"`
	Level   string   `json:"level"`
	Subject string   `json:"sub"`
	Proof   string   `json:"proof"`
	Sandbox bool     `json:"sandbox"`
}

// Verify checks a signed answer with ZOKA ID and marks it used: a proof is good once. Use it when a proof
// arrives from outside the application's own request — and whenever "once" matters: one ticket, one vote.
func (p *Proofs) Verify(ctx context.Context, token, nonce string) (*Proof, error) {
	if _, err := p.Check(ctx, token, nonce); err != nil {
		return nil, err
	}
	var out verdict
	if err := p.post(ctx, "/verify", map[string]string{"proof": token, "nonce": nonce}, &out); err != nil {
		return nil, err
	}
	if !out.Valid {
		return nil, ErrProofInvalid
	}
	return &Proof{Proven: out.Proven, Level: out.Level, Subject: out.Subject, Sandbox: out.Sandbox, Token: token}, nil
}

// Redeem takes the proof a person issued for this application, by the code the person handed over. A code is
// good once.
func (p *Proofs) Redeem(ctx context.Context, code string) (*Proof, error) {
	var out verdict
	if err := p.post(ctx, "/verify", map[string]string{"code": code}, &out); err != nil {
		return nil, err
	}
	if !out.Valid {
		return nil, ErrProofInvalid
	}
	// The signed answer it stood for is checked like any other; it carries no nonce.
	if _, err := p.Check(ctx, out.Proof, ""); err != nil {
		return nil, err
	}
	return &Proof{Proven: out.Proven, Level: out.Level, Subject: out.Subject, Token: out.Proof}, nil
}

// ProofUsage is the month's answers. The API is a preview until ZOKA's billing exists: it costs nothing, and
// the allowance is its limit.
type ProofUsage struct {
	Period    string         `json:"period"`
	Counts    map[string]int `json:"counts"` // by the strongest assurance in each answer
	Answers   int            `json:"answers"`
	Allowance int            `json:"allowance"`
	Left      int            `json:"left"`
}

// Usage reads the month's count.
func (p *Proofs) Usage(ctx context.Context) (*ProofUsage, error) {
	var out ProofUsage
	if err := p.c.rest(ctx, http.MethodGet, "/proofs/v1/usage", nil, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}
