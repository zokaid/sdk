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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.arpabet.com/value"
	"go.arpabet.com/value-rpc/valuerpc"
	"go.arpabet.com/value-rpc/valueserver"
	"go.uber.org/zap"
)

// standIn stands in for ZOKA ID's socket: value-rpc over a WebSocket at /api/v1/rpc, opened with the product's key —
// whatever the key, as ZOKA ID's is: a call says that the key is not known. It answers the AI models' calls here, and
// notices and the event stream in notices_test.go. ("pid_door" is refused at the door, as
// another server may.) In the minute of a roll the stand-in answers some of the sockets as a replica of an older
// release would.
type standIn struct {
	url string

	mu    sync.Mutex
	dials int      // the sockets asked for
	said  []string // what the calls were sent, as the stand-in read it
	// noSocket: the first sockets asked for are answered by a replica that has none — the service API's 401
	noSocket int
	// unknown: the first sockets after those are opened by a replica that knows no call
	unknown int
	// draining: the next calls are refused by a replica that goes
	draining int

	// notices (notices_test.go): capped refuses a notice past the day's cap; gone, a notice taken back already
	capped, gone bool
	// the event stream (notices_test.go): its log; cut ends the streams open, as a replica that goes does; mute makes
	// the next streams opened say nothing after their first batch; ended counts the streams the kit ended
	log   []wireEvent
	cut   int
	mute  int
	ended int
	// refuse: the next streams are refused so, as ZOKA ID refuses a key it no longer takes
	refuse error
}

func newStandIn(t *testing.T) *standIn {
	t.Helper()
	s := &standIn{}
	server := func(known bool) http.Handler {
		srv, h, err := valueserver.NewWebSocketHandler(zap.NewNop())
		if err != nil {
			t.Fatal(err)
		}
		srv.SetAuthenticator(func(_ valuerpc.MsgConn, credential value.Value) (string, error) {
			c, _ := credential.(value.String)
			if c == nil || c.Utf8() == "pid_door" {
				return "", valuerpc.NewError(valuerpc.CodeUnauthenticated, "unauthorized: this key is not known")
			}
			return c.Utf8(), nil
		})
		if known {
			_ = srv.AddFunction("notices.give", valuerpc.Any, valuerpc.Any, s.give)
			_ = srv.AddFunction("notices.withdraw", valuerpc.Any, valuerpc.Any, s.withdraw)
			_ = srv.AddOutgoingStream("events.watch", valuerpc.Any, s.watch)
			_ = srv.AddFunction("ai.models", valuerpc.Any, valuerpc.Any, s.models)
			_ = srv.AddFunction("ai.usage", valuerpc.Any, valuerpc.Any, s.usage)
		}
		go srv.Run()
		t.Cleanup(func() { _ = srv.Close() })
		return h
	}
	old, current := server(false), server(true)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != SocketPath {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		s.dials++
		n, noSocket, unknown := s.dials, s.noSocket, s.unknown
		s.mu.Unlock()
		switch {
		case n <= noSocket:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"a product's key is expected as the bearer"}}`))
		case n <= noSocket+unknown:
			old.ServeHTTP(w, r)
		default:
			current.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(hs.Close)
	s.url = hs.URL
	return s
}

func (s *standIn) refusedByDrain() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining > 0 {
		s.draining--
		return true
	}
	return false
}

// errNotKnown: a call on a socket that a key that is not known opened.
var errNotKnown = valuerpc.NewError(valuerpc.CodeUnauthenticated, "unauthorized: this key is not known")

func (s *standIn) models(ctx context.Context, args value.Value) (value.Value, error) {
	if valuerpc.PrincipalFromContext(ctx) != "pid_secret" {
		return nil, errNotKnown
	}
	if s.refusedByDrain() {
		return nil, valuerpc.NewError(valuerpc.CodeUnavailable, "draining: this replica of ZOKA ID is going away; try again")
	}
	var in aiModelsReq
	if err := value.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.said = append(s.said, "ai.models "+in.Integration)
	s.mu.Unlock()
	ollama := AIModel{ID: "ollama-ab12cd", Type: Ollama, Name: "The cluster's Ollama", URL: "http://ollama.ollama.svc.cluster.local:11434", Model: "llama3.2:3b",
		Models: []string{"llama3.2:3b", "qwen2.5:7b"}, Version: "ollama-ab12cd|1"}
	// a provider of an older ZOKA ID names one model alone
	claude := AIModel{ID: "anthropic-ef34gh", Type: Anthropic, Name: "Claude", URL: "https://api.anthropic.com", Model: "claude-sonnet-5-5", APIKey: "sk-ant-secret", Version: "anthropic-ef34gh|2"}
	var list []AIModel
	switch in.Integration {
	case "":
		list = []AIModel{ollama, claude}
	case claude.ID:
		list = []AIModel{claude}
	case "openai-ij56kl":
		return nil, valuerpc.NewError(valuerpc.CodeUnauthenticated, "forbidden: this AI model is not given to this product")
	default:
		return nil, valuerpc.NewError(valuerpc.CodeInvalidArgument, "not_found: there is no such AI model, or it is switched off")
	}
	return value.Marshal(&aiModelsReply{Models: list})
}

func (s *standIn) usage(ctx context.Context, args value.Value) (value.Value, error) {
	if valuerpc.PrincipalFromContext(ctx) != "pid_secret" {
		return nil, errNotKnown
	}
	if s.refusedByDrain() {
		return nil, valuerpc.NewError(valuerpc.CodeUnavailable, "draining: this replica of ZOKA ID is going away; try again")
	}
	var in aiUsageReq
	if err := value.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.said = append(s.said, fmt.Sprintf("ai.usage %s %s %d %d %d", in.Integration, in.Model, in.Calls, in.InputTokens, in.OutputTokens))
	s.mu.Unlock()
	if in.Integration != "ollama-ab12cd" {
		return nil, valuerpc.NewError(valuerpc.CodeInvalidArgument, "not_found: there is no such AI model, or it is switched off")
	}
	return value.EmptyMap(true), nil
}

func (s *standIn) seen() (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dials, strings.Join(s.said, "; ")
}

// The AI models given to a product, against a stand-in for ZOKA ID: what the kit asks on the service API's socket, and
// how it reads each answer. ZOKA ID's own suite runs the same calls against ZOKA ID itself.
func TestAIModelsAgainstAStandIn(t *testing.T) {
	s := newStandIn(t)
	ctx := context.Background()
	product := New(Config{Issuer: s.url, ClientID: "games", APIKey: "pid_secret"})
	defer product.Close()

	list, err := product.AIModels(ctx)
	if err != nil || len(list) != 2 || list[0].Type != Ollama || list[0].APIKey != "" || list[0].URL != "http://ollama.ollama.svc.cluster.local:11434" ||
		list[1].Type != Anthropic || list[1].APIKey != "sk-ant-secret" || list[1].Version != "anthropic-ef34gh|2" {
		t.Fatalf("the models given: %+v %v", list, err)
	}
	// a provider offers its models, the first the one to take; one of an older ZOKA ID names one alone
	if len(list[0].Models) != 2 || list[0].Models[1] != "qwen2.5:7b" || list[0].Model != "llama3.2:3b" || len(list[1].Models) != 1 || list[1].Models[0] != "claude-sonnet-5-5" {
		t.Fatalf("the models a provider offers: %+v", list)
	}
	if err := product.ReportAIUsage(ctx, "ollama-ab12cd", AIUsage{Model: "qwen2.5:7b", Calls: 3, InputTokens: 1200, OutputTokens: 340}); err != nil {
		t.Fatalf("what was spent, said: %v", err)
	}
	var e *Error
	if err := product.ReportAIUsage(ctx, "anthropic-zz", AIUsage{Model: "x"}); !errors.As(err, &e) || e.Code != "not_found" || e.Status != 404 {
		t.Fatalf("what was spent on a provider that is not there: %v", err)
	}
	m, err := product.AIModel(ctx, "anthropic-ef34gh")
	if err != nil || m.Model != "claude-sonnet-5-5" || m.APIKey != "sk-ant-secret" {
		t.Fatalf("one model: %+v %v", m, err)
	}
	if _, err := product.AIModel(ctx, "openai-ij56kl"); !errors.As(err, &e) || e.Code != "forbidden" || e.Status != 403 || e.Description != "this AI model is not given to this product" {
		t.Fatalf("a model given to another product: %v", err)
	}
	if _, err := product.AIModel(ctx, " "); !errors.As(err, &e) || e.Code != "invalid_request" || e.Status != 400 {
		t.Fatalf("no id: %v", err)
	}
	if _, err := product.AIModel(ctx, "a/b"); !errors.As(err, &e) || e.Code != "not_found" {
		t.Fatalf("no such model: %v", err)
	}
	// every call on the one socket
	dials, said := s.seen()
	if dials != 1 || said != "ai.models ; ai.usage ollama-ab12cd qwen2.5:7b 3 1200 340; ai.usage anthropic-zz x 0 0 0; ai.models anthropic-ef34gh; ai.models openai-ij56kl; ai.models a/b" {
		t.Fatalf("what the stand-in was asked: %d sockets, %s", dials, said)
	}
	// closed, and opened again by the next call
	if err := product.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := product.AIModels(ctx); err != nil {
		t.Fatalf("a call after Close: %v", err)
	}
	if dials, _ := s.seen(); dials != 2 {
		t.Fatalf("sockets after Close: %d", dials)
	}

	// a key that is not known: the call says it, and is not made again; nor where the door says it
	for _, key := range []string{"pid_other", "pid_door"} {
		other := New(Config{Issuer: s.url, APIKey: key})
		if _, err := other.AIModels(ctx); !errors.As(err, &e) || e.Code != "unauthorized" || e.Status != 401 {
			t.Fatalf("a key that is not known (%s): %v", key, err)
		}
		other.Close()
	}
	if dials, _ := s.seen(); dials != 4 {
		t.Fatalf("sockets asked for with keys that are not known: %d", dials-2)
	}
	if _, err := New(Config{Issuer: s.url}).AIModels(ctx); err == nil {
		t.Fatal("asked with no key")
	}
}

// The minute of a roll, at the kit: a replica of an older release that has no socket, one that does not know the call,
// one that goes — the call is made again on a fresh socket, and the product does not notice.
func TestTheKitsSocketThroughARoll(t *testing.T) {
	ctx := context.Background()
	s := newStandIn(t)
	s.noSocket, s.unknown = 2, 1
	product := New(Config{Issuer: s.url, APIKey: "pid_secret"})
	defer product.Close()
	if err := product.ReportAIUsage(ctx, "ollama-ab12cd", AIUsage{Model: "qwen2.5:7b", Calls: 1}); err != nil {
		t.Fatalf("a report through a roll: %v", err)
	}
	if dials, said := s.seen(); dials != 4 || said != "ai.usage ollama-ab12cd qwen2.5:7b 1 0 0" {
		t.Fatalf("through the roll: %d sockets, %s", dials, said)
	}
	// a replica that goes refuses the call before it makes it: made again, on a fresh socket
	s.mu.Lock()
	s.draining = 1
	s.mu.Unlock()
	if _, err := product.AIModels(ctx); err != nil {
		t.Fatalf("a call refused by a replica that goes: %v", err)
	}
	if dials, said := s.seen(); dials != 5 || !strings.HasSuffix(said, "; ai.models ") {
		t.Fatalf("after a replica that goes: %d sockets, %s", dials, said)
	}
	// a roll that does not end: said, after some seconds
	s = newStandIn(t)
	s.noSocket = 100
	other := New(Config{Issuer: s.url, APIKey: "pid_secret"})
	if _, err := other.AIModels(ctx); err == nil || !strings.Contains(err.Error(), "101") {
		t.Fatalf("no socket at all: %v", err)
	}
	if dials, _ := s.seen(); dials != 5 {
		t.Fatalf("sockets asked for where there is none: %d", dials)
	}
}
