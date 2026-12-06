// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package backend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Anthropic talks to the Anthropic Messages API (/v1/messages) as a SECOND,
// opt-in Backend — for cross-model experimentation alongside the local
// llama-server, NOT the local-sovereign default (a Claude connection leaves the
// machine). It is a thin, hand-rolled client (net/http + newline-framed SSE, the
// same shape as LlamaCppNative) rather than the official SDK, to keep the
// dependency surface lean. Ported from the llaminGO reference backend.
//
// Honest-budget note: the Messages API has no client-side tokenizer, so Tokenize
// and ApplyTemplate produce an APPROXIMATE pre-flight estimate; the authoritative
// count comes back exact in each response's usage (ChatStream sets Delta.Usage).
//
// Sampling note: on current models adaptive thinking is on and those models reject
// temperature/top_p/top_k (HTTP 400), so this backend sends no sampling knobs — a
// Claude "persona" is its system prompt alone. There is no SetThinking/SetSampling:
// thinking is always adaptive+summarized (so the reasoning streams as Delta.Reasoning,
// which is exactly what the Part B probe reads).
type Anthropic struct {
	apiKey      string
	baseURL     string
	version     string
	model       string
	maxTokens   int
	ctxWindow   int
	http        *http.Client
	idleTimeout time.Duration
}

const (
	anthropicDefaultBaseURL = "https://api.anthropic.com"
	// anthropicVersion is the anthropic-version request header (the API version).
	anthropicVersion = "2026-10-21"
	// anthropicDefaultModel is the cheapest current model — a deliberate default for a
	// metered experiment budget. Override with WithAnthropicModel (Sonnet/Opus when the
	// experiment needs more capability).
	anthropicDefaultModel = "claude-haiku-5-5"
	// anthropicDefaultMaxTokens is the output cap. The Messages API requires one; generous
	// because we always stream (no HTTP-timeout concern) and adaptive thinking shares it.
	anthropicDefaultMaxTokens = 16000
	// anthropicIdleTimeout is how long ChatStream tolerates silence before treating the
	// connection as dead. Reset on every line, so a long live generation is never cut off.
	anthropicIdleTimeout = 120 * time.Second
)

// AnthropicOption configures an Anthropic backend.
type AnthropicOption func(*Anthropic)

// WithAnthropicModel sets the model id (e.g. "claude-sonnet-5-5"). No date suffix.
func WithAnthropicModel(m string) AnthropicOption {
	return func(a *Anthropic) {
		if m != "" {
			a.model = m
		}
	}
}

// WithAnthropicMaxTokens overrides the output-token cap (default anthropicDefaultMaxTokens).
func WithAnthropicMaxTokens(n int) AnthropicOption {
	return func(a *Anthropic) {
		if n > 0 {
			a.maxTokens = n
		}
	}
}

// WithAnthropicBaseURL overrides the API base (default https://api.anthropic.com); mainly
// for tests pointing at a fake server.
func WithAnthropicBaseURL(u string) AnthropicOption {
	return func(a *Anthropic) {
		if u != "" {
			a.baseURL = strings.TrimRight(u, "/")
		}
	}
}

// WithAnthropicVersion overrides the anthropic-version header (default anthropicVersion).
func WithAnthropicVersion(v string) AnthropicOption {
	return func(a *Anthropic) {
		if v != "" {
			a.version = v
		}
	}
}

// WithAnthropicContextWindow overrides the context window reported by Props (used only by
// budget/metering display; the API enforces the real limit). Default: per-model lookup.
func WithAnthropicContextWindow(n int) AnthropicOption {
	return func(a *Anthropic) {
		if n > 0 {
			a.ctxWindow = n
		}
	}
}

// WithAnthropicHTTPClient sets the HTTP client (tests inject the fake server's client).
func WithAnthropicHTTPClient(c *http.Client) AnthropicOption {
	return func(a *Anthropic) {
		if c != nil {
			a.http = c
		}
	}
}

// WithAnthropicIdleTimeout overrides the stream idle watchdog (default anthropicIdleTimeout).
func WithAnthropicIdleTimeout(d time.Duration) AnthropicOption {
	return func(a *Anthropic) {
		if d > 0 {
			a.idleTimeout = d
		}
	}
}

// NewAnthropic returns an Anthropic backend using the given API key. The key is never
// persisted here — callers read it from the environment at construction.
func NewAnthropic(apiKey string, opts ...AnthropicOption) *Anthropic {
	a := &Anthropic{
		apiKey:      apiKey,
		baseURL:     anthropicDefaultBaseURL,
		version:     anthropicVersion,
		model:       anthropicDefaultModel,
		maxTokens:   anthropicDefaultMaxTokens,
		http:        http.DefaultClient,
		idleTimeout: anthropicIdleTimeout,
	}
	for _, o := range opts {
		o(a)
	}
	if a.ctxWindow == 0 {
		a.ctxWindow = anthropicContextWindow(a.model)
	}
	return a
}

var _ Backend = (*Anthropic)(nil)

// anthropicContextWindow is the context window to report for a model (display only; the
// API enforces the real limit). Current models are 1M; Haiku 4.5 is the 200K exception.
func anthropicContextWindow(model string) int {
	switch model {
	case "claude-haiku-4-5":
		return 200000
	default:
		return 1000000
	}
}

// Model returns the configured model id (for logging).
func (a *Anthropic) Model() string { return a.model }

// Props reports the configured model and context window. No network call — the Messages
// API has no /props equivalent, and the context window is known per model.
func (a *Anthropic) Props(ctx context.Context) (Props, error) {
	return Props{NCtx: a.ctxWindow, ModelID: a.model, ModelAlias: a.model}, nil
}

// Tokenize returns an APPROXIMATE token count for a pre-flight estimate. The Messages API
// has no client-side tokenizer; the authoritative count comes from response usage.
func (a *Anthropic) Tokenize(ctx context.Context, text string) (int, error) {
	return anthropicApproxTokens(text), nil
}

// anthropicApproxTokens is a deterministic ~4-characters-per-token estimate.
func anthropicApproxTokens(s string) int {
	n := len([]rune(s))
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

// ApplyTemplate flattens messages to a role-tagged string, used only to feed a pre-flight
// estimate. The real templating happens server-side at Anthropic.
func (a *Anthropic) ApplyTemplate(ctx context.Context, msgs []Message) (string, error) {
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(string(m.Role))
		b.WriteByte('\n')
		b.WriteString(m.Content)
	}
	return b.String(), nil
}

// ChatStream streams a completion over /v1/messages. Text and reasoning stream as they
// arrive; streamed tool-call inputs are accumulated by block index and delivered,
// assembled, on the terminal (Done) delta along with the authoritative usage.
func (a *Anthropic) ChatStream(ctx context.Context, req ChatRequest, fn func(Delta) error) error {
	body, err := a.buildRequest(req)
	if err != nil {
		return err
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var timedOut atomic.Bool
	watchdog := time.AfterFunc(a.idleTimeout, func() {
		timedOut.Store(true)
		cancel()
	})
	defer watchdog.Stop()

	resp, err := a.post(reqCtx, "/v1/messages", body)
	if err != nil {
		if timedOut.Load() {
			return fmt.Errorf("anthropic: no response for %s — the API may be unreachable", a.idleTimeout)
		}
		return err
	}
	defer resp.Body.Close()
	watchdog.Reset(a.idleTimeout)

	acc := map[int]*ToolCall{}
	var order []int
	var usage *Usage
	emittedDone := false
	emitDone := func() error {
		if emittedDone {
			return nil
		}
		emittedDone = true
		if usage != nil {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
		d := Delta{Done: true, Usage: usage}
		sort.Ints(order)
		for _, idx := range order {
			d.ToolCalls = append(d.ToolCalls, *acc[idx])
		}
		return fn(d)
	}

	br := bufio.NewReader(resp.Body)
	for {
		line, readErr := br.ReadString('\n')
		if readErr == nil {
			watchdog.Reset(a.idleTimeout)
		}
		if data, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data:"); ok {
			if data = strings.TrimSpace(data); data != "" {
				if err := a.handleEvent(data, acc, &order, &usage, fn); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if timedOut.Load() {
				return fmt.Errorf("anthropic: stream went silent for %s — the API connection may have dropped", a.idleTimeout)
			}
			return fmt.Errorf("anthropic: read stream: %w", readErr)
		}
	}
	return emitDone()
}

// handleEvent parses one SSE data line and updates the accumulators / emits deltas. Content
// and reasoning are emitted as they arrive; the terminal Done delta is emitted by emitDone.
func (a *Anthropic) handleEvent(data string, acc map[int]*ToolCall, order *[]int, usage **Usage, fn func(Delta) error) error {
	ev, err := parseAnthropicEvent(data)
	if err != nil {
		return fmt.Errorf("anthropic: parse stream event: %w", err)
	}
	switch ev.Type {
	case "message_start":
		if ev.Message != nil && ev.Message.Usage != nil {
			*usage = &Usage{PromptTokens: ev.Message.Usage.InputTokens, CompletionTokens: ev.Message.Usage.OutputTokens}
		}
	case "content_block_start":
		if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
			tc := &ToolCall{ID: ev.ContentBlock.ID, Type: "function"}
			tc.Function.Name = ev.ContentBlock.Name
			acc[ev.Index] = tc
			*order = append(*order, ev.Index)
		}
	case "content_block_delta":
		if ev.Delta == nil {
			return nil
		}
		switch ev.Delta.Type {
		case "text_delta":
			if ev.Delta.Text != "" {
				return fn(Delta{Content: ev.Delta.Text})
			}
		case "thinking_delta":
			if ev.Delta.Thinking != "" {
				return fn(Delta{Reasoning: ev.Delta.Thinking})
			}
		case "input_json_delta":
			if tc := acc[ev.Index]; tc != nil {
				tc.Function.Arguments += ev.Delta.PartialJSON
			}
		}
	case "message_delta":
		if ev.Usage != nil {
			if *usage == nil {
				*usage = &Usage{}
			}
			(*usage).CompletionTokens = ev.Usage.OutputTokens
		}
	case "error":
		if ev.Error != nil {
			return fmt.Errorf("anthropic: stream error: %s: %s", ev.Error.Type, ev.Error.Message)
		}
		return fmt.Errorf("anthropic: stream error")
	}
	return nil
}

// anthropicEvent is the union of SSE event fields ChatStream reads. Each event's "type"
// selects which nested fields are present.
type anthropicEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage *anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type anthropicUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

func parseAnthropicEvent(data string) (anthropicEvent, error) {
	var e anthropicEvent
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return anthropicEvent{}, err
	}
	return e, nil
}

// buildRequest translates a ChatRequest into the Messages API request body.
func (a *Anthropic) buildRequest(req ChatRequest) (map[string]any, error) {
	system, msgs, err := toAnthropicMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":      a.model,
		"max_tokens": a.maxTokens,
		"stream":     true,
		"messages":   msgs,
		// Adaptive thinking on, summarized so the reasoning trace streams (Delta.Reasoning).
		// No temperature/top_p — rejected with thinking on.
		"thinking": map[string]any{"type": "adaptive", "display": "summarized"},
	}
	if system != "" {
		body["system"] = system
	}
	if len(req.Tools) > 0 {
		body["tools"] = anthropicToolsWire(req.Tools)
	}
	return body, nil
}

// anthropicMsg and the block types are the wire shapes for the Messages API.
type anthropicMsg struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type anthropicTextBlock struct {
	Type string `json:"type"` // "text"
	Text string `json:"text"`
}

type anthropicToolUseBlock struct {
	Type  string          `json:"type"` // "tool_use"
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type anthropicToolResultBlock struct {
	Type      string `json:"type"` // "tool_result"
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
}

// toAnthropicMessages translates mushuk's OpenAI-shaped messages into the Messages API
// shape: system messages lift to the top-level `system` string; assistant tool calls
// become tool_use blocks; tool results become tool_result blocks inside a user message.
// Adjacent same-role messages are merged so the result strictly alternates user/assistant,
// which the API requires.
func toAnthropicMessages(in []Message) (system string, out []anthropicMsg, err error) {
	var systems []string
	for _, m := range in {
		switch m.Role {
		case RoleSystem:
			if strings.TrimSpace(m.Content) != "" {
				systems = append(systems, m.Content)
			}
		case RoleUser:
			out = appendBlocks(out, "user", []any{anthropicTextBlock{Type: "text", Text: m.Content}})
		case RoleAssistant:
			var blocks []any
			if m.Content != "" {
				blocks = append(blocks, anthropicTextBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				input := json.RawMessage(tc.Function.Arguments)
				if len(bytes.TrimSpace([]byte(tc.Function.Arguments))) == 0 {
					input = json.RawMessage("{}")
				}
				blocks = append(blocks, anthropicToolUseBlock{Type: "tool_use", ID: tc.ID, Name: tc.Function.Name, Input: input})
			}
			out = appendBlocks(out, "assistant", blocks)
		case RoleTool:
			out = appendBlocks(out, "user", []any{anthropicToolResultBlock{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content}})
		default:
			return "", nil, fmt.Errorf("anthropic: unknown message role %q", m.Role)
		}
	}
	return strings.Join(systems, "\n\n"), out, nil
}

// appendBlocks adds content blocks as a message of the given role, merging into the previous
// message when it has the same role (keeping strict user/assistant alternation). Empty block
// slices are dropped.
func appendBlocks(out []anthropicMsg, role string, blocks []any) []anthropicMsg {
	if len(blocks) == 0 {
		return out
	}
	if n := len(out); n > 0 && out[n-1].Role == role {
		out[n-1].Content = append(out[n-1].Content, blocks...)
		return out
	}
	return append(out, anthropicMsg{Role: role, Content: blocks})
}

// anthropicToolsWire maps tool definitions to the Messages API shape. input_schema is
// required, so a tool with no parameters gets an empty object schema.
func anthropicToolsWire(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		m := map[string]any{"name": t.Name, "description": t.Description}
		if len(t.Parameters) > 0 {
			m["input_schema"] = t.Parameters
		} else {
			m["input_schema"] = map[string]any{"type": "object"}
		}
		out = append(out, m)
	}
	return out
}

func (a *Anthropic) post(ctx context.Context, path string, body any) (*http.Response, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+path, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.apiKey)
	req.Header.Set("anthropic-version", a.version)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("anthropic: POST %s: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, fmt.Errorf("anthropic: POST %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return resp, nil
}
