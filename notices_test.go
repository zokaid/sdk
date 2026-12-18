/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: Apache-2.0
 *
 */

package zokaid

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Notices and health against a stand-in for ZOKA ID: what the kit sends, and how it reads each answer. ZOKA ID's
// own suite runs the same calls against ZOKA ID itself.
func TestNoticesAndHealthAgainstAStandIn(t *testing.T) {
	type seen struct {
		method, uri, auth string
		body              map[string]any
	}
	var calls []seen
	answer := func(w http.ResponseWriter, status int, v string) {
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "3600")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, v)
	}
	healthy, capped, gone := true, false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		calls = append(calls, seen{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), body})
		switch {
		case r.URL.Path == "/api/v1/health" && healthy:
			answer(w, 200, `{"data":{"ok":true,"issuer":"https://zokaid.com","keys":2}}`)
		case r.URL.Path == "/api/v1/health":
			answer(w, 503, `{"error":{"code":"unavailable","message":"ZOKA ID cannot answer right now"}}`)
		case r.Method == http.MethodPost && capped:
			answer(w, 429, `{"error":{"code":"capped","message":"counted, not given"}}`)
		case r.Method == http.MethodPost:
			answer(w, 200, `{"data":{"id":"01ABC","state":"given"}}`)
		case r.Method == http.MethodDelete && gone:
			answer(w, 404, `{"error":{"code":"not_found","message":"this product gave this account no such notice"}}`)
		case r.Method == http.MethodDelete:
			gone = true
			answer(w, 200, `{"data":{"withdrawn":true}}`)
		default:
			answer(w, 404, `{"error":{"code":"not_found","message":"no such call"}}`)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	h, err := New(Config{Issuer: srv.URL + "/"}).Health(ctx)
	if err != nil || !h.OK || h.Keys != 2 || calls[0].auth != "" {
		t.Fatalf("health: %+v %v, sent %+v", h, err, calls[0])
	}
	product := New(Config{Issuer: srv.URL, ClientID: "games", APIKey: "pid_secret"})
	until := time.UnixMilli(1893456000000)
	id, state, err := product.Notify(ctx, Notice{Account: "acc1", Title: "Your table is ready", Link: "https://games.example/t/42", DedupeKey: "t42", Expires: until})
	sent := calls[len(calls)-1]
	if err != nil || id != "01ABC" || state != Given || sent.auth != "Bearer pid_secret" || sent.uri != "/api/v1/notifications" ||
		sent.body["account"] != "acc1" || sent.body["dedupe_key"] != "t42" || sent.body["expires_at"] != float64(until.UnixMilli()) {
		t.Fatalf("a notice: %q %q %v, sent %+v", id, state, err, sent)
	}
	capped = true
	if _, _, err := product.Notify(ctx, Notice{Account: "acc1", Title: "One more"}); !errors.Is(err, ErrCapped) {
		t.Fatalf("past the day's cap: %v", err)
	}
	if err := product.Withdraw(ctx, "acc 1", "01/A"); err != nil || calls[len(calls)-1].uri != "/api/v1/notifications/01%2FA?account=acc+1" {
		t.Fatalf("taking a notice back: %v, sent %+v", err, calls[len(calls)-1])
	}
	var e *Error
	if err := product.Withdraw(ctx, "acc 1", "01/A"); !errors.As(err, &e) || e.Code != "not_found" || e.Status != 404 {
		t.Fatalf("taking it back twice: %v", err)
	}
	healthy = false
	if _, err := product.Health(ctx); !errors.As(err, &e) || e.Code != "unavailable" || e.Status != 503 {
		t.Fatalf("health that cannot answer: %v", err)
	}
	if _, _, err := New(Config{Issuer: srv.URL}).Notify(ctx, Notice{Account: "acc1", Title: "t"}); err == nil {
		t.Fatal("a notice with no key was sent")
	}
}
