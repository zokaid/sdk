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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.arpabet.com/value"
	"go.arpabet.com/value-rpc/valuerpc"
)

// give: notices.give at the stand-in (ai_test.go: standIn).
func (s *standIn) give(ctx context.Context, args value.Value) (value.Value, error) {
	if valuerpc.PrincipalFromContext(ctx) != "pid_secret" {
		return nil, errNotKnown
	}
	var in wireNotice
	if err := value.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.said = append(s.said, fmt.Sprintf("notices.give %s|%s|%s|%s|%d", in.Account, in.Title, in.Link, in.DedupeKey, in.ExpiresAt))
	if s.capped {
		return nil, valuerpc.NewError(valuerpc.CodeResourceExhausted, "capped: this product has given this account its notices of the day: this one was counted, not given")
	}
	return value.Marshal(&wireGiven{ID: "01ABC", State: Given})
}

// withdraw: notices.withdraw at the stand-in.
func (s *standIn) withdraw(ctx context.Context, args value.Value) (value.Value, error) {
	if valuerpc.PrincipalFromContext(ctx) != "pid_secret" {
		return nil, errNotKnown
	}
	var in wireNoticeRef
	if err := value.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.said = append(s.said, "notices.withdraw "+in.Account+"|"+in.ID)
	if s.gone {
		return nil, valuerpc.NewError(valuerpc.CodeInvalidArgument, "not_found: this product gave this account no such notice")
	}
	s.gone = true
	return value.EmptyMap(true), nil
}

// watch: events.watch at the stand-in — its log after the id asked, at once; then each event added, and a batch with no
// events every 50 ms, as ZOKA ID's beat. A stream opened while mute counts says nothing after its first batch; cut
// ends the streams that are open; one that the kit ends is counted.
func (s *standIn) watch(ctx context.Context, args value.Value) (<-chan value.Value, error) {
	if valuerpc.PrincipalFromContext(ctx) != "pid_secret" {
		return nil, errNotKnown
	}
	if s.refusedByDrain() {
		return nil, valuerpc.NewError(valuerpc.CodeUnavailable, "draining: this replica of ZOKA ID is going away; try again")
	}
	s.mu.Lock()
	refuse := s.refuse
	s.mu.Unlock()
	if refuse != nil {
		return nil, refuse
	}
	var in wireEventsReq
	if err := value.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.said = append(s.said, "events.watch "+in.After)
	mute, cut := s.mute > 0, s.cut
	if mute {
		s.mute--
	}
	s.mu.Unlock()
	out := make(chan value.Value)
	go func() {
		defer close(out)
		defer func() {
			if ctx.Err() != nil {
				s.set(func() { s.ended++ })
			}
		}()
		after, first := in.After, true
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			s.mu.Lock()
			b := wireEvents{Next: after}
			for _, e := range s.log {
				if e.ID > after {
					b.Events = append(b.Events, e)
					b.Next = e.ID
				}
			}
			ended := s.cut != cut
			s.mu.Unlock()
			if ended {
				return
			}
			if first || !mute {
				v, _ := value.Marshal(&b)
				select {
				case out <- v:
				case <-ctx.Done():
					return
				}
				first, after = false, b.Next
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return out, nil
}

// emit adds events to the stand-in's log, by their ids, in order.
func (s *standIn) emit(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.log = append(s.log, wireEvent{ID: id, Type: "account.suspended", Sub: "acc" + id, Data: map[string]string{"why": "test"}, At: 1})
	}
}

func (s *standIn) set(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// endedByKit counts the streams the kit ended.
func (s *standIn) endedByKit() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

// within waits until cond holds, at most d.
func within(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	for began := time.Now(); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > d {
			t.Fatalf("%s: not within %s", what, d)
		}
	}
}

// opened counts the streams asked after an id.
func (s *standIn) opened(after string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, said := range s.said {
		if said == "events.watch "+after {
			n++
		}
	}
	return n
}

// Notices against the stand-in for ZOKA ID's socket, and health over HTTP: what the kit sends, and how it reads each
// answer. ZOKA ID's own suite runs the same calls against ZOKA ID itself.
func TestNoticesAndHealthAgainstAStandIn(t *testing.T) {
	ctx := context.Background()
	healthy, auth := true, "none"
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path != "/api/v1/health":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"no such call"}}`)
		case healthy:
			_, _ = io.WriteString(w, `{"data":{"ok":true,"issuer":"https://zokaid.com","keys":2}}`)
		default:
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"ZOKA ID cannot answer right now"}}`)
		}
	}))
	defer hs.Close()
	h, err := New(Config{Issuer: hs.URL + "/", APIKey: "pid_secret"}).Health(ctx)
	if err != nil || !h.OK || h.Keys != 2 || auth != "" {
		t.Fatalf("health: %+v %v, the key sent as %q", h, err, auth)
	}
	healthy = false
	var e *Error
	if _, err := New(Config{Issuer: hs.URL}).Health(ctx); !errors.As(err, &e) || e.Code != "unavailable" || e.Status != 503 {
		t.Fatalf("health that cannot answer: %v", err)
	}

	s := newStandIn(t)
	product := New(Config{Issuer: s.url, ClientID: "games", APIKey: "pid_secret"})
	defer product.Close()
	until := time.UnixMilli(1893456000000)
	id, state, err := product.Notify(ctx, Notice{Account: "acc1", Title: "Your table is ready", Link: "https://games.example/t/42", DedupeKey: "t42", Expires: until})
	if _, said := s.seen(); err != nil || id != "01ABC" || state != Given || said != "notices.give acc1|Your table is ready|https://games.example/t/42|t42|1893456000000" {
		t.Fatalf("a notice: %q %q %v, said %q", id, state, err, said)
	}
	s.set(func() { s.capped = true })
	if _, _, err := product.Notify(ctx, Notice{Account: "acc1", Title: "One more"}); !errors.Is(err, ErrCapped) {
		t.Fatalf("past the day's cap: %v", err)
	}
	if err := product.Withdraw(ctx, "acc 1", "01/A"); err != nil {
		t.Fatalf("taking a notice back: %v", err)
	}
	if _, said := s.seen(); !strings.HasSuffix(said, "; notices.withdraw acc 1|01/A") {
		t.Fatalf("what taking it back said: %q", said)
	}
	if err := product.Withdraw(ctx, "acc 1", "01/A"); !errors.As(err, &e) || e.Code != "not_found" || e.Status != 404 {
		t.Fatalf("taking it back twice: %v", err)
	}
	if dials, _ := s.seen(); dials != 1 {
		t.Fatalf("the calls were made on %d sockets", dials)
	}
	if _, _, err := New(Config{Issuer: s.url}).Notify(ctx, Notice{Account: "acc1", Title: "t"}); err == nil || !strings.Contains(err.Error(), "APIKey") {
		t.Fatalf("a notice with no key: %v", err)
	}
	stranger := New(Config{Issuer: s.url, APIKey: "pid_nobodys"})
	defer stranger.Close()
	if _, _, err := stranger.Notify(ctx, Notice{Account: "acc1", Title: "t"}); !errors.As(err, &e) || e.Code != "unauthorized" || e.Status != 401 || e.Description != "this key is not known" {
		t.Fatalf("a notice with a key that is not known: %v", err)
	}
}

// The event stream against the stand-in: Events reads what is there and waits for what comes; Watch keeps one stream
// open past the time a call may take, hands each event to fn once and in order, and opens the stream again after the
// last id it was given — when a replica that goes ends it, when it says nothing, and when the replica asked refuses it
// because it goes.
func TestTheEventStreamAgainstAStandIn(t *testing.T) {
	defer func(a, b, c time.Duration) { socketTimeout, eventsSilence, watchPause = a, b, c }(socketTimeout, eventsSilence, watchPause)
	socketTimeout, eventsSilence, watchPause = 300*time.Millisecond, 400*time.Millisecond, 50*time.Millisecond
	ctx := context.Background()
	s := newStandIn(t)
	s.emit("01", "02")
	product := New(Config{Issuer: s.url, ClientID: "games", APIKey: "pid_secret"})
	defer product.Close()
	ids := func(list []Event) string {
		var out []string
		for _, e := range list {
			out = append(out, e.ID)
		}
		return strings.Join(out, ",")
	}
	if list, next, err := product.Events(ctx, "", 0); err != nil || ids(list) != "01,02" || next != "02" || list[0].Data["why"] != "test" || list[1].Sub != "acc02" {
		t.Fatalf("what is there: %+v %q %v", list, next, err)
	}
	if list, next, err := product.Events(ctx, "02", 0); err != nil || len(list) != 0 || next != "02" {
		t.Fatalf("nothing after the last: %+v %q %v", list, next, err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		s.emit("03")
	}()
	if list, next, err := product.Events(ctx, "02", 2*time.Second); err != nil || ids(list) != "03" || next != "03" {
		t.Fatalf("held until there is one: %+v %q %v", list, next, err)
	}
	began := time.Now()
	if list, next, err := product.Events(ctx, "03", 200*time.Millisecond); err != nil || len(list) != 0 || next != "03" || time.Since(began) < 200*time.Millisecond {
		t.Fatalf("held, and none came: %+v %q %v after %s", list, next, err, time.Since(began))
	}
	// each stream Events read is ended at ZOKA ID as Events answers, and the socket stays open for the next call
	within(t, time.Second, "the four streams of Events ended", func() bool { return s.endedByKit() == 4 })
	if dials, _ := s.seen(); dials != 1 {
		t.Fatalf("Events opened %d sockets", dials)
	}

	got := make(chan Event, 32)
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- product.Watch(wctx, "01", func(e Event) { got <- e }) }()
	var seen []string
	expect := func(id string) {
		t.Helper()
		select {
		case e := <-got:
			seen = append(seen, e.ID)
			if e.ID != id {
				t.Fatalf("Watch handed %s; %s was next (seen %v)", e.ID, id, seen)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("Watch handed nothing; %s was next (seen %v)", id, seen)
		}
	}
	expect("02")
	expect("03")
	// one stream, past more than twice the time a call may take
	time.Sleep(700 * time.Millisecond)
	s.emit("04")
	expect("04")
	if n := s.opened("01"); n != 1 || s.opened("04") != 0 {
		t.Fatalf("the streams Watch opened: %d after 01", n)
	}
	// a replica that goes ends the stream: another is opened after the last id it was given
	s.set(func() { s.cut++ })
	s.emit("05")
	expect("05")
	if s.opened("04") != 1 {
		t.Fatalf("after the stream ended: %d opened after 04", s.opened("04"))
	}
	// one that says nothing is taken for lost, and opened again
	s.set(func() { s.mute, s.cut = 1, s.cut+1 })
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		mute := 1
		s.set(func() { mute = s.mute })
		if mute == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stream that ended was not opened again")
		}
	}
	time.Sleep(50 * time.Millisecond) // the stream that says nothing said its first batch
	s.emit("06")
	expect("06")
	if s.opened("05") != 2 {
		_, said := s.seen()
		t.Fatalf("after a stream that said nothing: %d opened after 05 — %s", s.opened("05"), said)
	}
	// the replica asked refuses the stream because it goes: asked again on a fresh socket
	dials, _ := s.seen()
	s.set(func() { s.draining, s.cut = 1, s.cut+1 })
	s.emit("07")
	expect("07")
	if after, _ := s.seen(); after-dials < 2 {
		t.Fatalf("a stream refused by a replica that goes was asked again on %d sockets", after-dials)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch ended with %v", err)
	}
	select {
	case e := <-got:
		t.Fatalf("an event handed twice: %s (seen %v)", e.ID, seen)
	default:
	}
	var e *Error
	stranger := New(Config{Issuer: s.url, APIKey: "pid_nobodys"})
	defer stranger.Close()
	if _, _, err := stranger.Events(ctx, "", 0); !errors.As(err, &e) || e.Code != "unauthorized" || e.Status != 401 {
		t.Fatalf("the stream asked with a key that is not known: %v", err)
	}

	// a key ZOKA ID refuses ends Watch, with ZOKA ID's error — opened again, the stream would be refused again: a key
	// that is not known, at once; and while the stream is open, a key replaced — the stream ends, and opening it again
	// is refused, saying when the key was replaced — and one whose scope no longer opens it
	tctx, tcancel := context.WithTimeout(ctx, 5*time.Second)
	defer tcancel()
	began = time.Now()
	if err := stranger.Watch(tctx, "", func(Event) {}); !errors.As(err, &e) || e.Code != "unauthorized" || time.Since(began) > time.Second {
		t.Fatalf("Watch with a key that is not known: %v, after %s", err, time.Since(began))
	}
	for _, refusal := range []struct{ code, said string }{
		{"unauthorized", "this key was replaced on 24 Dec 2026; use the new key"},
		{"forbidden", "this key does not have the scope events:read"},
	} {
		p := New(Config{Issuer: s.url, APIKey: "pid_secret"})
		opened := s.opened("07")
		done := make(chan error, 1)
		go func() { done <- p.Watch(tctx, "07", func(Event) {}) }()
		within(t, time.Second, "the stream opened", func() bool { return s.opened("07") == opened+1 })
		s.set(func() {
			s.refuse, s.cut = valuerpc.NewError(valuerpc.CodeUnauthenticated, "%s: %s", refusal.code, refusal.said), s.cut+1
		})
		select {
		case err := <-done:
			if !errors.As(err, &e) || e.Code != refusal.code || e.Description != refusal.said {
				t.Fatalf("Watch when ZOKA ID refused the key (%s): %v", refusal.code, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("Watch went on when ZOKA ID refused the key (%s)", refusal.code)
		}
		_ = p.Close()
		s.set(func() { s.refuse = nil })
	}

	// Watch stopped, and the kit closed straight after, as a product that stops does: its stream ends at ZOKA ID at once,
	// and not minutes later, when the replica lets the socket go
	s2 := newStandIn(t)
	s2.emit("01")
	p2 := New(Config{Issuer: s2.url, APIKey: "pid_secret"})
	wctx2, cancel2 := context.WithCancel(ctx)
	done2 := make(chan error, 1)
	go func() { done2 <- p2.Watch(wctx2, "", func(Event) {}) }()
	within(t, time.Second, "the stream opened", func() bool { return s2.opened("") == 1 })
	cancel2()
	<-done2
	_ = p2.Close()
	within(t, time.Second, "the stream of a Watch stopped and closed, ended at ZOKA ID", func() bool { return s2.endedByKit() == 1 })
}
