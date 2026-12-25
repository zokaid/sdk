/*
 *
 * Copyright 2026-present Karagatan LLC.
 * SPDX-License-Identifier: BUSL-1.1
 *
 */

package zokaid

import (
	"context"
	"strings"
)

/*
AI models: the AI providers ZOKA ID gives a product — Claude at Anthropic, OpenAI or an API that speaks OpenAI's, an
Ollama server —, each with the models the product may choose among. ZOKA's admins keep them in ZOKA ID's admin
console (Settings → AI) and name the products each is given to; the product reads where the provider is, its
models and its key, and calls a model itself — what it sends the model never passes through ZOKA ID. The calls carry
the product's key with the scope integrations:read:ai; the answer holds the provider's key, so it stays on the
product's server.

	models, err := zid.AIModels(ctx)
	// models[0].Type "ollama", URL "http://ollama.ollama.svc.cluster.local:11434", Models ["llama3.2:3b", "qwen2.5:7b"]

Model is the first of Models: the one to take when the product has no reason to choose another.

Read them at start, and again when the event stream says EventIntegrationChanged (Watch): a provider that is
switched off, or no longer given to the product, is no longer in the list. Version changes whenever a provider's
settings do.

What the product spent is said back with ReportAIUsage — what it spent since it last said, every minute or so,
rather than at every call: ZOKA ID's console shows it, by provider, product and model, in tokens. Nothing is charged
by it.

These calls are made on the service API's socket (socket.go), which stays open for the next: Close closes it.
*/

// The kinds of AI provider.
const (
	Anthropic = "anthropic" // Anthropic's Messages API, at URL (https://api.anthropic.com): the key in x-api-key
	OpenAI    = "openai"    // an OpenAI API, at URL with its version (https://api.openai.com/v1): the key as the bearer
	Ollama    = "ollama"    // Ollama's own API, at URL (http://ollama.ollama.svc.cluster.local:11434): no key, unless one is given
)

// EventIntegrationChanged is the event that tells a product that a provider given to it changed, was switched on
// or off, deleted, or given to it or taken from it: its data says the integration's id, its kind ("ai"), and given
// ("true" or "false"). Read AIModels again.
const EventIntegrationChanged = "integration.changed"

// AIModel is an AI provider ZOKA ID gives this product, with the models it may choose among.
type AIModel struct {
	ID   string `json:"id" value:"id,omitempty"`
	Type string `json:"type" value:"type,omitempty"` // Anthropic, OpenAI or Ollama
	Name string `json:"name" value:"name,omitempty"`
	// URL is the base address the provider's own SDK takes.
	URL string `json:"url" value:"url,omitempty"`
	// Model is the first of Models.
	Model  string   `json:"model" value:"model,omitempty"`
	Models []string `json:"models" value:"models,omitempty"`
	// APIKey is empty where the API asks for none: an Ollama, or an OpenAI API inside the cluster.
	APIKey  string `json:"api_key,omitempty" value:"api_key,omitempty"`
	Version string `json:"version" value:"version,omitempty"`
}

// The socket's ai.models: every provider given to the product, or the one asked for.
type aiModelsReq struct {
	Integration string `value:"integration,omitempty"`
}

type aiModelsReply struct {
	Models []AIModel `value:"models,omitempty"`
}

// AIModels lists the AI providers given to this product — none is an empty list.
func (c *Client) AIModels(ctx context.Context) ([]AIModel, error) {
	var out aiModelsReply
	if err := c.call(ctx, "ai.models", &aiModelsReq{}, &out); err != nil {
		return nil, err
	}
	if out.Models == nil {
		out.Models = []AIModel{}
	}
	for i := range out.Models {
		out.Models[i].fill()
	}
	return out.Models, nil
}

// AIModel reads one AI provider by its id. One that is not there, or is switched off, is an *Error of the code
// not_found; one that is not given to this product, forbidden.
func (c *Client) AIModel(ctx context.Context, id string) (*AIModel, error) {
	if strings.TrimSpace(id) == "" {
		return nil, &Error{Code: "invalid_request", Description: "say which AI model: its id", Status: 400}
	}
	var out aiModelsReply
	if err := c.call(ctx, "ai.models", &aiModelsReq{Integration: id}, &out); err != nil {
		return nil, err
	}
	if len(out.Models) != 1 {
		return nil, &Error{Code: "bad_answer", Description: "ZOKA ID answered with no AI model"}
	}
	m := out.Models[0]
	m.fill()
	return &m, nil
}

// fill: a provider of an older ZOKA ID names one model alone.
func (m *AIModel) fill() {
	if len(m.Models) == 0 && m.Model != "" {
		m.Models = []string{m.Model}
	}
}

// AIUsage is what the product spent on one model since it last said: its calls — one when it says none — and the
// tokens that went in and came out.
type AIUsage struct {
	Model        string
	Calls        int64
	InputTokens  int64
	OutputTokens int64
}

// The socket's ai.usage.
type aiUsageReq struct {
	Integration  string `value:"integration,omitempty"`
	Model        string `value:"model,omitempty"`
	Calls        int64  `value:"calls,omitempty"`
	InputTokens  int64  `value:"input_tokens,omitempty"`
	OutputTokens int64  `value:"output_tokens,omitempty"`
}

// ReportAIUsage says what the product spent on a model of a provider given to it. A model the provider does not
// offer is an *Error of the code invalid_request; a provider that is not there, or is switched off, not_found.
func (c *Client) ReportAIUsage(ctx context.Context, id string, u AIUsage) error {
	return c.call(ctx, "ai.usage", &aiUsageReq{Integration: id, Model: u.Model, Calls: u.Calls, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens}, nil)
}
