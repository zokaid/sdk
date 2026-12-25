/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: BUSL-1.1
 *
 */

/*
Package zokaid is what a Go product needs to use ZOKA ID: the code a person types and its poll (QRO),
the redirect flow, the verification of what ZOKA ID signs, the sign-out calls, and the service API with its
events.

It is the Go part of ZOKA ID's SDK, github.com/zokaid/sdk, under the Business Source License 1.1 (LICENSE): production
use is granted, except offering it to third parties as a hosted or embedded service that competes with Karagatan LLC's
products, and each version is under the MPL 2.0 four years after it is published. It imports the standard library
and, for the service API's socket (socket.go) — notices, the event stream, the AI models —, value-rpc:
go.arpabet.com/value-rpc, the protocol ZOKA ID speaks there, under the same license. Each version of it comes with
the ZOKA ID release of the same number, whose tests ran it against the service.

	import zokaid "github.com/zokaid/sdk"

	id := zokaid.New(zokaid.Config{Issuer: "https://zokaid.com", ClientID: "chat-desktop"})

	// an app that waits: show auth.UserCode and auth.VerificationURIComplete as a QR, then
	auth, _ := id.StartDevice(ctx, zokaid.Device{Kind: "computer", Name: "Work laptop"})
	tokens, _ := id.Wait(ctx, auth, publicKeyJWK)
	who, _ := id.VerifyIDToken(ctx, tokens.IDToken, "")

A product never sees a credential: it sees a subject, an organization and what the scopes allow.
*/
package zokaid

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.arpabet.com/value"
	"go.arpabet.com/value-rpc/valueclient"
)

// Config says which ZOKA ID, and who is asking.
type Config struct {
	// Issuer is ZOKA ID's address, exactly: https://zokaid.com.
	Issuer string
	// ClientID and ClientSecret are the application's registration; a public client — a native app — has no
	// secret.
	ClientID     string
	ClientSecret string
	// RedirectURL is where the redirect flow comes back to.
	RedirectURL string
	// Scopes asked for; "openid profile" when empty.
	Scopes []string
	// APIKey is the application's key: a product's for the service API, an asker's for the proofs API ("pid_…").
	APIKey string
	// Sandbox accepts answers about the sandbox's made-up accounts (Proofs): for an asker's own tests, never
	// where an answer decides something.
	Sandbox bool
	// HTTP is the client to call with; a client with a 40-second timeout when nil.
	HTTP *http.Client
}

// Client talks to one ZOKA ID as one application. Close closes the service API's socket, when a call opened it.
type Client struct {
	cfg Config
	// sock is the service API's socket while it is open, and ended when a stream on it was last ended (socket.go).
	sock  valueclient.Client
	ended time.Time

	mu      sync.Mutex
	doc     *discovery
	keys    map[string]crypto.PublicKey
	fetched time.Time
}

type discovery struct {
	Issuer      string `json:"issuer"`
	Authorize   string `json:"authorization_endpoint"`
	Token       string `json:"token_endpoint"`
	UserInfo    string `json:"userinfo_endpoint"`
	JWKS        string `json:"jwks_uri"`
	Revocation  string `json:"revocation_endpoint"`
	EndSession  string `json:"end_session_endpoint"`
	DeviceStart string `json:"device_authorization_endpoint"`
}

// New makes a client.
func New(cfg Config) *Client {
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile"}
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 40 * time.Second}
	}
	return &Client{cfg: cfg, keys: map[string]crypto.PublicKey{}}
}

// Error is an answer of ZOKA ID that says no.
type Error struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
	Status      int    `json:"-"`
}

func (e *Error) Error() string {
	if e.Description != "" {
		return e.Code + ": " + e.Description
	}
	return e.Code
}

// What a poll answers while there is nothing to collect.
var (
	ErrPending  = errors.New("the person has not connected this device yet")
	ErrSlowDown = errors.New("polling too fast")
	ErrDenied   = errors.New("the person did not connect this device")
	ErrExpired  = errors.New("the code has expired; show a fresh one")
	// ErrToken is a token that does not verify: one answer whatever was wrong with it.
	ErrToken = errors.New("the token is not valid")
	// ErrGone is a grant that does not stand any more: the app was disconnected, or the account cannot be used.
	ErrGone = errors.New("this app is not connected any more; connect it again")
)

var b64 = base64.RawURLEncoding

// --- discovery and the keys ----------------------------------------------------------------

func (c *Client) discover(ctx context.Context) (*discovery, error) {
	c.mu.Lock()
	doc := c.doc
	c.mu.Unlock()
	if doc != nil {
		return doc, nil
	}
	var d discovery
	if err := c.getJSON(ctx, c.cfg.Issuer+"/.well-known/openid-configuration", "", &d); err != nil {
		return nil, err
	}
	// The issuer in the document is the issuer that was asked: anything else is another provider answering.
	if d.Issuer != c.cfg.Issuer {
		return nil, fmt.Errorf("zokaid: the provider at %s says it is %s", c.cfg.Issuer, d.Issuer)
	}
	c.mu.Lock()
	c.doc = &d
	c.mu.Unlock()
	return &d, nil
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (j jwk) public() (crypto.PublicKey, error) {
	switch j.Kty {
	case "RSA":
		n, err1 := b64.DecodeString(j.N)
		e, err2 := b64.DecodeString(j.E)
		if err1 != nil || err2 != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			return nil, ErrToken
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	case "EC":
		x, err1 := b64.DecodeString(j.X)
		y, err2 := b64.DecodeString(j.Y)
		if err1 != nil || err2 != nil || j.Crv != "P-256" {
			return nil, ErrToken
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return nil, ErrToken
		}
		return pub, nil
	}
	return nil, ErrToken
}

// key finds a published key. The set is cached; a key that is not known fetches it again, at most once in
// ten seconds — which is how a rotation reaches a product.
func (c *Client) key(ctx context.Context, kid string) (crypto.PublicKey, error) {
	c.mu.Lock()
	k, ok := c.keys[kid]
	stale := time.Since(c.fetched) > 10*time.Second
	c.mu.Unlock()
	if ok {
		return k, nil
	}
	if !stale {
		return nil, ErrToken
	}
	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, doc.JWKS, "", &set); err != nil {
		return nil, err
	}
	keys := map[string]crypto.PublicKey{}
	for _, j := range set.Keys {
		if pub, err := j.public(); err == nil {
			keys[j.Kid] = pub
		}
	}
	c.mu.Lock()
	c.keys, c.fetched = keys, time.Now()
	k, ok = c.keys[kid]
	c.mu.Unlock()
	if !ok {
		return nil, ErrToken
	}
	return k, nil
}

// verify checks a token's signature against the published keys and decodes its claims. RS256 only: what
// ZOKA ID signs tokens with.
func (c *Client) verify(ctx context.Context, token, typ string, claims any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrToken
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	hb, err := b64.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &header) != nil {
		return ErrToken
	}
	if header.Alg != "RS256" || (typ != "" && !strings.EqualFold(header.Typ, typ)) {
		return ErrToken
	}
	pub, err := c.key(ctx, header.Kid)
	if err != nil {
		return err
	}
	rsaKey, ok := pub.(*rsa.PublicKey)
	if !ok {
		return ErrToken
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return ErrToken
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(rsaKey, crypto.SHA256, sum[:], sig) != nil {
		return ErrToken
	}
	body, err := b64.DecodeString(parts[1])
	if err != nil || json.Unmarshal(body, claims) != nil {
		return ErrToken
	}
	return nil
}

// Claims is who signed in, as an ID token says it.
type Claims struct {
	Issuer   string   `json:"iss"`
	Subject  string   `json:"sub"` // the account: its id for a ZOKA product, a name of this application's own for a third party
	Audience string   `json:"aud"`
	Expires  int64    `json:"exp"`
	IssuedAt int64    `json:"iat"`
	AuthTime int64    `json:"auth_time"`
	Nonce    string   `json:"nonce"`
	SID      string   `json:"sid"` // the ZOKA ID session: a product ties its own session to it
	AMR      []string `json:"amr"`
	ACR      string   `json:"acr"`
	Org      string   `json:"org"` // "0" for a person's own account
	Username string   `json:"preferred_username"`
	Name     string   `json:"name"`
	Locale   string   `json:"locale"`
	Email    string   `json:"email"`
	Level    int      `json:"zoka:level"`
	// Staff is the person's role on this application's staff, as its list in ZOKA ID gives it — admin, operator,
	// reviewer: the application's own words. Empty for anyone not on the list. ZOKA ID says the role; what it
	// allows is the application's to decide.
	Staff string `json:"zoka:staff"`
}

// Passkey tells whether the sign-in was a passkey's with its user verified — not a recovery code's.
func (c Claims) Passkey() bool { return c.ACR == "urn:zoka:acr:mfa" }

// VerifyIDToken checks an ID token: the signature, the issuer, that it was made for this application, that
// it has not expired, and the nonce when one was sent.
func (c *Client) VerifyIDToken(ctx context.Context, token, nonce string) (*Claims, error) {
	var cl Claims
	if err := c.verify(ctx, token, "JWT", &cl); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if cl.Issuer != c.cfg.Issuer || cl.Audience != c.cfg.ClientID || cl.Expires <= now-30 || cl.Subject == "" || (nonce != "" && cl.Nonce != nonce) {
		return nil, ErrToken
	}
	return &cl, nil
}

// --- the redirect flow ---------------------------------------------------------------------------

// NewVerifier makes a PKCE verifier; Challenge is what goes into the request.
func NewVerifier() string { return random(32) }

func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return b64.EncodeToString(sum[:])
}

// NewState makes a value for state or nonce.
func NewState() string { return random(18) }

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return b64.EncodeToString(b)
}

// AuthOption changes an authorization request.
type AuthOption func(q url.Values)

// Fresh asks the person to confirm that it is them before the answer, with what the account signs in with — a
// passkey, or its password. Passkey asks for a passkey's sign-in.
func Fresh() AuthOption { return func(q url.Values) { q.Set("max_age", "0") } }

// Passkey asks for a session signed in with a passkey: a password, or a recovery code, is one factor and does
// not answer it. The ID token says which it was in amr ("pk" or "hwk" with "user"; "pwd"; "rc") and in acr.
func Passkey() AuthOption { return func(q url.Values) { q.Set("acr_values", "urn:zoka:acr:mfa") } }

// Prompt sets prompt: none, login, select_account, create — "create" is a product's Join button.
func Prompt(p string) AuthOption { return func(q url.Values) { q.Set("prompt", p) } }

// AuthURL builds the address to send the browser to. The caller keeps state, nonce and the verifier with the
// browser's own session, and checks state when the browser comes back.
func (c *Client) AuthURL(ctx context.Context, state, nonce, verifier string, opts ...AuthOption) (string, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {c.cfg.ClientID}, "redirect_uri": {c.cfg.RedirectURL}, "scope": {strings.Join(c.cfg.Scopes, " ")},
		"state": {state}, "nonce": {nonce}, "code_challenge": {Challenge(verifier)}, "code_challenge_method": {"S256"},
	}
	for _, o := range opts {
		o(q)
	}
	return doc.Authorize + "?" + q.Encode(), nil
}

// Tokens is what ZOKA ID gives an application.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

func (c *Client) token(ctx context.Context, form url.Values) (*Tokens, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	var t Tokens
	if err := c.postForm(ctx, doc.Token, form, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Exchange redeems the code the browser came back with. The answer's issuer ("iss" in the redirect) is the
// caller's to compare with Issuer before calling this.
func (c *Client) Exchange(ctx context.Context, code, verifier string) (*Tokens, error) {
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.cfg.RedirectURL}, "code_verifier": {verifier}})
}

// Refresh redeems a refresh token. The answer carries a new one: the old one is spent, and using it again
// ends the whole connection. ErrGone when the app was disconnected.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*Tokens, error) {
	t, err := c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
	var e *Error
	if errors.As(err, &e) && e.Code == "invalid_grant" {
		return nil, ErrGone
	}
	return t, err
}

// --- QRO: a code that can always be typed ------------------------------------------------------------

// Device is what an app says about the device it runs on.
type Device struct {
	ID       string // one id per installation, where the platform allows: the device keeps its row and its name
	Kind     string // phone | tablet | computer | tv | headless | hardware | browser
	Platform string // "Android 15"
	Model    string // "Pixel 9"
	Name     string // what the device is called, if it has a name
	Agent    string // the app, as a person reads it: "ZOKA Messenger 1.0"
}

// DeviceAuth is a request an app shows: the code, where it is typed, and what a QR carries.
type DeviceAuth struct {
	DeviceCode              string `json:"device_code"` // the app's own secret: never shown
	UserCode                string `json:"user_code"`   // BQ7K-3MXE: shown large; typed in any letter case
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"` // the QR, and "Continue at ZOKA ID"
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	At                      time.Time
}

// Expired tells whether the code can still be typed.
func (d *DeviceAuth) Expired() bool {
	return time.Since(d.At) >= time.Duration(d.ExpiresIn)*time.Second
}

// StartDevice asks for a code to show.
func (c *Client) StartDevice(ctx context.Context, dev Device) (*DeviceAuth, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	form := url.Values{"scope": {strings.Join(c.cfg.Scopes, " ")}}
	for k, v := range map[string]string{"device_id": dev.ID, "device_kind": dev.Kind, "device_platform": dev.Platform, "device_model": dev.Model, "device_name": dev.Name, "device_agent": dev.Agent} {
		if v != "" {
			form.Set(k, v)
		}
	}
	var a DeviceAuth
	if err := c.postForm(ctx, doc.DeviceStart, form, &a); err != nil {
		return nil, err
	}
	a.At = time.Now()
	if a.Interval <= 0 {
		a.Interval = 5
	}
	return &a, nil
}

// Poll asks once whether the person connected the device. deviceKey is the public half of the key the device
// made for itself (NewDeviceKey), or empty. ErrPending and ErrSlowDown mean "ask again"; ErrDenied and
// ErrExpired mean "show a fresh code".
func (c *Client) Poll(ctx context.Context, a *DeviceAuth, deviceKey string) (*Tokens, error) {
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {a.DeviceCode}}
	if deviceKey != "" {
		form.Set("device_key", deviceKey)
	}
	t, err := c.token(ctx, form)
	var e *Error
	if errors.As(err, &e) {
		switch e.Code {
		case "authorization_pending":
			return nil, ErrPending
		case "slow_down":
			return nil, ErrSlowDown
		case "access_denied":
			return nil, ErrDenied
		case "expired_token", "invalid_grant":
			return nil, ErrExpired
		}
	}
	return t, err
}

// Wait polls at the interval ZOKA ID named until the person connects the device, refuses, or the code runs
// out. A server out of reach is tried again: the code is still good.
func (c *Client) Wait(ctx context.Context, a *DeviceAuth, deviceKey string) (*Tokens, error) {
	interval := time.Duration(a.Interval) * time.Second
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		if a.Expired() {
			return nil, ErrExpired
		}
		t, err := c.Poll(ctx, a, deviceKey)
		switch {
		case err == nil:
			return t, nil
		case errors.Is(err, ErrPending):
		case errors.Is(err, ErrSlowDown):
			interval += 5 * time.Second // RFC 8628 §3.5
		case errors.Is(err, ErrDenied), errors.Is(err, ErrExpired):
			return nil, err
		default:
			var e *Error
			if errors.As(err, &e) && e.Status < 500 {
				return nil, err
			}
			// the network, or ZOKA ID answering "try again": the code is still good
		}
	}
}

// NewDeviceKey makes the key a device keeps for itself: a P-256 key, made on the device and never
// leaving it. It returns the key and its public half as the JWK to send with the first poll.
func NewDeviceKey() (*ecdsa.PrivateKey, string, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	pub, _ := json.Marshal(map[string]string{"kty": "EC", "crv": "P-256",
		"x": b64.EncodeToString(k.X.FillBytes(make([]byte, 32))), "y": b64.EncodeToString(k.Y.FillBytes(make([]byte, 32)))})
	return k, string(pub), nil
}

// --- signing out ---------------------------------------------------------------------------------------

// Revoke is the app signing itself out: the connection ends at ZOKA ID as well.
func (c *Client) Revoke(ctx context.Context, token string) error {
	doc, err := c.discover(ctx)
	if err != nil {
		return err
	}
	return c.postForm(ctx, doc.Revocation, url.Values{"token": {token}}, nil)
}

// LogoutURL is where to send the browser to sign it out of ZOKA ID as well, and where it comes back to.
func (c *Client) LogoutURL(ctx context.Context, idToken, returnTo, state string) (string, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	q := url.Values{"id_token_hint": {idToken}}
	if returnTo != "" {
		q.Set("post_logout_redirect_uri", returnTo)
	}
	if state != "" {
		q.Set("state", state)
	}
	return doc.EndSession + "?" + q.Encode(), nil
}

// LogoutClaims is a back-channel logout: the ZOKA ID session that ended, and whose it was.
type LogoutClaims struct {
	Issuer   string         `json:"iss"`
	Subject  string         `json:"sub"`
	Audience string         `json:"aud"`
	Expires  int64          `json:"exp"`
	SID      string         `json:"sid"`
	JTI      string         `json:"jti"`
	Nonce    *string        `json:"nonce"`
	Events   map[string]any `json:"events"`
}

// VerifyLogoutToken checks a logout token ZOKA ID posted (OpenID Connect Back-Channel Logout 1.0 §2.6).
func (c *Client) VerifyLogoutToken(ctx context.Context, token string) (*LogoutClaims, error) {
	var cl LogoutClaims
	if err := c.verify(ctx, token, "logout+jwt", &cl); err != nil {
		return nil, err
	}
	if cl.Issuer != c.cfg.Issuer || cl.Audience != c.cfg.ClientID || cl.Expires <= time.Now().Unix()-30 || cl.Nonce != nil || (cl.SID == "" && cl.Subject == "") {
		return nil, ErrToken
	}
	if _, ok := cl.Events["http://schemas.openid.net/event/backchannel-logout"]; !ok {
		return nil, ErrToken
	}
	return &cl, nil
}

// BackchannelHandler is the receiving end of ZOKA ID's sign-out call: the address a product registers as
// backchannel_logout_uri. ended is called with the subject and the ZOKA ID session; the product ends the
// sessions it tied to it.
func (c *Client) BackchannelHandler(ended func(ctx context.Context, sub, sid string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			http.Error(w, "POST", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		cl, err := c.VerifyLogoutToken(r.Context(), r.PostForm.Get("logout_token"))
		if err != nil {
			http.Error(w, "the logout token is not valid", http.StatusBadRequest)
			return
		}
		ended(r.Context(), cl.Subject, cl.SID)
		w.WriteHeader(http.StatusOK)
	})
}

// UserInfo reads the claims an access token opens. ErrGone when the app was disconnected: an access token is
// read live.
func (c *Client) UserInfo(ctx context.Context, accessToken string) (map[string]any, error) {
	doc, err := c.discover(ctx)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = c.getJSON(ctx, doc.UserInfo, accessToken, &out)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusUnauthorized {
		return nil, ErrGone
	}
	return out, err
}

// --- the service API for products ------------------------------------------------------------------------

// Account is an account as a product may know it.
type Account struct {
	ID       string   `json:"id"`
	Org      string   `json:"org"`
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Lang     string   `json:"lang"`
	Country  string   `json:"country"`
	Region   string   `json:"region"`
	Status   string   `json:"status"`
	Level    int      `json:"level"`
	Badges   []string `json:"badges"`
	Mark     string   `json:"mark"`
	Email    string   `json:"email"`
	OrgRole  string   `json:"org_role"`
	Version  int64    `json:"version"`
}

// Usable tells whether the account may be served.
func (a Account) Usable() bool { return a.Status == "active" }

type apiEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) api(ctx context.Context, method, path string, body io.Reader, contentType string, out any) error {
	return c.rest(ctx, method, "/api/v1"+path, body, contentType, out)
}

// rest makes a call of one of ZOKA ID's keyed APIs — the service API for products, the proofs API for askers —
// and unwraps its answer.
func (c *Client) rest(ctx context.Context, method, path string, body io.Reader, contentType string, out any) error {
	if c.cfg.APIKey == "" {
		return errors.New("zokaid: this call needs the application's key (Config.APIKey)")
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.Issuer+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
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
		return &Error{Code: env.Error.Code, Description: env.Error.Message, Status: resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(env.Data, out)
}

// Account reads an account by its subject.
func (c *Client) Account(ctx context.Context, sub string) (*Account, error) {
	var a Account
	if err := c.api(ctx, http.MethodGet, "/accounts/"+url.PathEscape(sub), nil, "", &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// Event is a line of the product event stream.
type Event struct {
	ID   string            `json:"id"`
	Type string            `json:"type"` // account.suspended | session.revoked | device.disconnected | data.export.requested | …
	Sub  string            `json:"sub"`
	Org  string            `json:"org"`
	Data map[string]string `json:"data"`
	At   int64             `json:"at"`
}

// Events reads the stream after an id: the events there are, oldest first, and next — the id to pass the next time.
// With wait, the call is held until there is an event, at most wait. An event is delivered at least once. The stream is
// read on the service API's socket, which pushes it (events.watch); Watch keeps it open.
func (c *Client) Events(ctx context.Context, after string, wait time.Duration) (events []Event, next string, err error) {
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	ch, cli, end, err := c.stream(sctx, "events.watch", wireEventsReq{After: after})
	if err != nil {
		return nil, after, err
	}
	open := true
	defer func() {
		if open {
			end()
		}
	}()
	var waited <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		waited = t.C
	}
	silence := time.NewTimer(eventsSilence)
	defer silence.Stop()
	next, got := after, false
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				// a replica that goes ends the stream: the next one is opened on a fresh socket
				open = false
				c.retire(cli, false)
				if got {
					return nil, next, nil
				}
				return nil, after, &Error{Code: "unavailable", Description: "the event stream ended before it said anything; try again", Status: 503}
			}
			var b wireEvents
			if err := value.Unmarshal(v, &b); err != nil {
				return nil, after, fmt.Errorf("zokaid: the event stream: %w", err)
			}
			got = true
			if b.Next != "" {
				next = b.Next
			}
			if len(b.Events) > 0 || wait <= 0 {
				return b.events(), next, nil
			}
			silence.Reset(eventsSilence)
		case <-waited:
			if got {
				return nil, next, nil
			}
			waited, wait = nil, 0 // the first batch is the answer
		case <-silence.C:
			c.retire(cli, false)
			return nil, next, &Error{Code: "unavailable", Description: "the event stream said nothing for " + eventsSilence.String(), Status: 503}
		case <-ctx.Done():
			return nil, next, ctx.Err()
		}
	}
}

// Watch reads the stream for as long as ctx lives and hands each event to fn, in order. It starts after the id given —
// a product keeps the last id it handled —, keeps the stream open on the service API's socket, and opens it again by
// itself after the last id it was given: when it ends — a replica of ZOKA ID that goes ends it —, when it says nothing
// for a minute, and when ZOKA ID is out of reach. It returns, with ZOKA ID's *Error, when ZOKA ID refuses the key —
// unauthorized: a key that is not known, or one replaced, whose error says when — or the key's scope — forbidden: it
// does not open events:read —: asked again, it would be refused again, and the product is to learn it. Cancel ctx to
// stop it, before Close: the stream then ends at ZOKA ID at once.
func (c *Client) Watch(ctx context.Context, after string, fn func(Event)) error {
	for {
		var err error
		after, err = c.watch(ctx, after, fn)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var refused *Error
		if errors.As(err, &refused) && (refused.Code == "unauthorized" || refused.Code == "forbidden") {
			return err
		}
		pause := watchPause
		if err != nil {
			pause *= 3
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// watch keeps one stream open until it ends, and answers the id to open the next one after.
func (c *Client) watch(ctx context.Context, after string, fn func(Event)) (string, error) {
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	ch, cli, end, err := c.stream(sctx, "events.watch", wireEventsReq{After: after})
	if err != nil {
		return after, err
	}
	open := true
	defer func() {
		if open {
			end()
		}
	}()
	silence := time.NewTimer(eventsSilence)
	defer silence.Stop()
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				open = false
				c.retire(cli, false)
				return after, nil
			}
			var b wireEvents
			if err := value.Unmarshal(v, &b); err != nil {
				return after, fmt.Errorf("zokaid: the event stream: %w", err)
			}
			for _, e := range b.events() {
				fn(e)
			}
			if b.Next != "" {
				after = b.Next
			}
			silence.Reset(eventsSilence)
		case <-silence.C:
			c.retire(cli, false)
			return after, errors.New("zokaid: the event stream said nothing for " + eventsSilence.String())
		case <-ctx.Done():
			return after, ctx.Err()
		}
	}
}

var (
	// eventsSilence: a stream that said nothing for so long — ZOKA ID says something every twenty-five seconds at
	// least — is taken for lost, and opened again on a fresh socket. A test shortens it.
	eventsSilence = time.Minute
	// watchPause is how long Watch waits before it opens the stream again: three times as long after an error.
	watchPause = time.Second
)

// wireEventsReq opens events.watch after an id.
type wireEventsReq struct {
	After string `value:"after,omitempty"`
}

// wireEvents is a batch of the stream as the socket carries it: none in a batch that says the stream is alive.
type wireEvents struct {
	Events []wireEvent `value:"events,omitempty"`
	Next   string      `value:"next,omitempty"`
}

type wireEvent struct {
	ID   string            `value:"id,omitempty"`
	Type string            `value:"type,omitempty"`
	Sub  string            `value:"sub,omitempty"`
	Org  string            `value:"org,omitempty"`
	Data map[string]string `value:"data,omitempty"`
	At   int64             `value:"at,omitempty"`
}

func (b wireEvents) events() []Event {
	out := make([]Event, len(b.Events))
	for i, e := range b.Events {
		out[i] = Event{ID: e.ID, Type: e.Type, Sub: e.Sub, Org: e.Org, Data: e.Data, At: e.At}
	}
	return out
}

// PutExportPart answers data.export.requested: the product's records for the account, as JSON Lines — one
// record per line.
func (c *Client) PutExportPart(ctx context.Context, job string, jsonLines io.Reader) error {
	return c.api(ctx, http.MethodPut, "/exports/"+url.PathEscape(job)+"/parts/"+url.PathEscape(c.cfg.ClientID), jsonLines, "application/x-ndjson", nil)
}

// ReportErasure tells ZOKA ID what the product erased for an account: why is asked (data.erase.requested),
// deleted, sealed or purged; state is erased or failed.
func (c *Client) ReportErasure(ctx context.Context, sub, why, state, note string) error {
	body, _ := json.Marshal(map[string]string{"sub": sub, "why": why, "state": state, "note": note})
	return c.api(ctx, http.MethodPost, "/erasures", bytes.NewReader(body), "application/json", nil)
}

// --- plumbing ----------------------------------------------------------------------------------------------

func (c *Client) postForm(ctx context.Context, endpoint string, form url.Values, out any) error {
	if c.cfg.ClientSecret == "" {
		form.Set("client_id", c.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	}
	return c.do(req, out)
}

func (c *Client) getJSON(ctx context.Context, endpoint, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode}
		if json.Unmarshal(raw, e) != nil || e.Code == "" {
			e.Code, e.Description = "http_"+strconv.Itoa(resp.StatusCode), "ZOKA ID answered "+resp.Status
		}
		return e
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}
