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
	"sync"
	"sync/atomic"
	"time"
)

// LlamaCppNative talks to a llama.cpp `llama-server` over its native endpoints
// (/props, /tokenize, /apply-template) and the OpenAI-compatible streaming chat
// endpoint. It is the only Backend implementation.
type LlamaCppNative struct {
	mu                   sync.RWMutex
	baseURL              string
	token                string
	temperature          *float64
	minP                 *float64
	seed                 *int  // fixed sampling seed → reproducible generations at a given temperature
	thinking             *bool   // enable_thinking template kwarg: nil = server/model default, else forced on/off
	effort               string  // reasoning_effort template kwarg (e.g. low/medium/xhigh); "" = don't set
	http                 *http.Client
	idleTimeout          time.Duration
	lostInThoughtTimeout time.Duration
}

// streamIdleTimeout is how long ChatStream waits for any data from llama-server
// before giving up. A live generation streams tokens continuously, and even a
// large prompt's first-token latency on the biggest local models stays well under
// this; a longer silence means the server crashed or was OOM-killed (e.g. by a
// shared-GPU image load), so the read is aborted and an error surfaced rather than
// freezing the turn forever. Override with WithStreamIdleTimeout.
const streamIdleTimeout = 120 * time.Second

// defaultLostInThought bounds how long a single generation may run in total before
// ChatStream treats the model as "lost in thought" and aborts. The idle-timeout
// above catches a *silent* stream (a dead backend); this catches the opposite — a
// stream that never stops, emitting reasoning or tokens without ever finishing. A
// damaged or incompletely-downloaded model (an abliterated one whose refusal path
// was removed is the extreme case) can loop like this and hold the turn open
// forever. The cap is deliberately generous — far longer than any normal reply — so
// it never truncates a real, even slow, generation; it only guarantees the turn
// always ends on its own, with a clear message, instead of freezing. Override with
// WithLostInThoughtTimeout.
const defaultLostInThought = 5 * time.Minute

// errLostInThought is the error ChatStream returns when the lost-in-thought watchdog
// fires: a single generation ran past d without ever finishing.
func errLostInThought(d time.Duration) error {
	return fmt.Errorf("llama: the model got lost in thought — it ran for %s without finishing. The model may be damaged, incompletely downloaded, or stuck; try regenerating or switching models", d)
}

// Option configures a LlamaCppNative.
type Option func(*LlamaCppNative)

// WithHTTPClient sets the HTTP client (tests inject the fake server's client).
func WithHTTPClient(c *http.Client) Option { return func(l *LlamaCppNative) { l.http = c } }

// WithToken sets a bearer token for an auth-fronted reverse proxy.
func WithToken(t string) Option { return func(l *LlamaCppNative) { l.token = t } }

// WithStreamIdleTimeout overrides how long ChatStream tolerates silence from
// llama-server before treating it as dead (default streamIdleTimeout). Tests set
// it small; a caller may raise it for an unusually slow endpoint.
func WithStreamIdleTimeout(d time.Duration) Option {
	return func(l *LlamaCppNative) {
		if d > 0 {
			l.idleTimeout = d
		}
	}
}

// WithLostInThoughtTimeout overrides how long ChatStream lets a single generation
// run before treating the model as lost in thought and aborting (default
// defaultLostInThought). Tests set it small; a caller on very slow hardware may
// raise it. A non-positive value disables the cap.
func WithLostInThoughtTimeout(d time.Duration) Option {
	return func(l *LlamaCppNative) { l.lostInThoughtTimeout = d }
}

// New returns a LlamaCppNative for the given base URL (e.g.
// "http://localhost:8080" or "https://host/llama"); a trailing slash is fine.
func New(baseURL string, opts ...Option) *LlamaCppNative {
	l := &LlamaCppNative{
		baseURL:              strings.TrimRight(baseURL, "/"),
		http:                 http.DefaultClient,
		idleTimeout:          streamIdleTimeout,
		lostInThoughtTimeout: defaultLostInThought,
	}
	for _, o := range opts {
		o(l)
	}
	return l
}

var _ Backend = (*LlamaCppNative)(nil)

// Reconfigurable is a Backend whose connection can be re-pointed at runtime; the
// settings endpoint hot-swaps the llama-server URL and token.
type Reconfigurable interface {
	SetConnection(baseURL, token string)
	// SetSampling sets the sampling applied to every turn — the active connection's
	// temperature and min_p. A nil pointer means "leave it to the server/model
	// default": it is omitted from the request, not sent as a value.
	SetSampling(temperature, minP *float64)
	BaseURL() string
	Token() string
}

var _ Reconfigurable = (*LlamaCppNative)(nil)

// SetConnection re-points the backend at a new base URL and bearer token at
// runtime. Safe for concurrent use with in-flight requests.
func (l *LlamaCppNative) SetConnection(baseURL, token string) {
	l.mu.Lock()
	l.baseURL = strings.TrimRight(baseURL, "/")
	l.token = token
	l.mu.Unlock()
}

// SetSampling sets the sampling knobs sent with every turn (nil = omit, i.e. the
// server/model default). Safe for concurrent use with in-flight requests.
func (l *LlamaCppNative) SetSampling(temperature, minP *float64) {
	l.mu.Lock()
	l.temperature = temperature
	l.minP = minP
	l.mu.Unlock()
}

// SetSeed fixes the sampling seed so generations are reproducible at a given
// temperature (nil = omit; the server picks a random seed). Safe for concurrent use.
func (l *LlamaCppNative) SetSeed(seed *int) {
	l.mu.Lock()
	l.seed = seed
	l.mu.Unlock()
}

// SetThinking forces the model's thinking on or off via the chat template's
// `enable_thinking` kwarg (nil = leave the model/server default). llama-server applies
// each model's own template, so this is interpreted per-model (ignored by models with
// no thinking block). Safe for concurrent use.
func (l *LlamaCppNative) SetThinking(enable *bool) {
	l.mu.Lock()
	l.thinking = enable
	l.mu.Unlock()
}

// SetEffort sets the chat template's `reasoning_effort` kwarg (e.g. "low"/"medium"/"xhigh"
// for models that expose graded thinking; "" leaves it unset). Interpreted per-model by
// the template (ignored where unsupported). Safe for concurrent use.
func (l *LlamaCppNative) SetEffort(level string) {
	l.mu.Lock()
	l.effort = level
	l.mu.Unlock()
}

// BaseURL returns the backend's current base URL.
func (l *LlamaCppNative) BaseURL() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.baseURL
}

// Token returns the backend's current bearer token (empty if none).
func (l *LlamaCppNative) Token() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.token
}

// Props reads /props for the context size, model, and chat template.
func (l *LlamaCppNative) Props(ctx context.Context) (Props, error) {
	var raw struct {
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		NCtxTop      int    `json:"n_ctx"`
		ModelPath    string `json:"model_path"`
		ModelAlias   string `json:"model_alias"`
		ChatTemplate string `json:"chat_template"`
	}
	if err := l.getJSON(ctx, "/props", &raw); err != nil {
		return Props{}, err
	}
	nctx := raw.DefaultGenerationSettings.NCtx
	if nctx == 0 {
		nctx = raw.NCtxTop
	}
	return Props{NCtx: nctx, ModelID: raw.ModelPath, ModelAlias: raw.ModelAlias, ChatTemplate: raw.ChatTemplate}, nil
}

// Tokenize returns the token count for a rendered string via /tokenize.
func (l *LlamaCppNative) Tokenize(ctx context.Context, text string) (int, error) {
	var raw struct {
		Tokens []json.RawMessage `json:"tokens"`
	}
	if err := l.postJSON(ctx, "/tokenize", map[string]any{"content": text}, &raw); err != nil {
		return 0, err
	}
	return len(raw.Tokens), nil
}

// ApplyTemplate renders messages through the model's chat template.
func (l *LlamaCppNative) ApplyTemplate(ctx context.Context, msgs []Message) (string, error) {
	var raw struct {
		Prompt string `json:"prompt"`
	}
	if err := l.postJSON(ctx, "/apply-template", map[string]any{"messages": msgs}, &raw); err != nil {
		return "", err
	}
	return raw.Prompt, nil
}

// ChatStream streams a completion over /v1/chat/completions. Content and
// reasoning stream as they arrive; streamed tool-call fragments are accumulated
// by index and delivered, assembled, on the terminal (Done) delta along with
// the authoritative usage.
func (l *LlamaCppNative) ChatStream(ctx context.Context, req ChatRequest, fn func(Delta) error) error {
	body := map[string]any{
		"messages":       req.Messages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if len(req.Tools) > 0 {
		body["tools"] = toolsWire(req.Tools)
	}
	// The active connection's sampling + thinking (nil = leave it to the server/model default).
	l.mu.RLock()
	temp, minP, seed, thinking, effort := l.temperature, l.minP, l.seed, l.thinking, l.effort
	l.mu.RUnlock()
	// Merge per-request template kwargs with the connection's thinking switch + effort.
	kwargs := map[string]any{}
	for k, v := range req.TemplateKwargs {
		kwargs[k] = v
	}
	if thinking != nil {
		kwargs["enable_thinking"] = *thinking
	}
	if effort != "" {
		kwargs["reasoning_effort"] = effort
	}
	if len(kwargs) > 0 {
		body["chat_template_kwargs"] = kwargs
	}
	if temp != nil {
		body["temperature"] = *temp
	}
	if minP != nil {
		body["min_p"] = *minP
	}
	if seed != nil {
		body["seed"] = *seed
	}
	// Watchdog against a silently dead backend: a shared-GPU image load can OOM
	// llama-server mid-turn, after which the stream read below would block forever
	// and freeze the turn. If no data arrives for l.idleTimeout, cancel the request
	// so the read returns, and surface a clear error instead of hanging. Reset on
	// every line, so a long but live generation is never cut off.
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var timedOut atomic.Bool
	watchdog := time.AfterFunc(l.idleTimeout, func() {
		timedOut.Store(true)
		cancel()
	})
	defer watchdog.Stop()

	// Second watchdog, the opposite failure: a model "lost in thought" that never
	// stops generating. The idle one above resets on every line, so a stream that
	// keeps emitting (endless reasoning from a damaged or looping model) would hold
	// the turn open forever. This one is NOT reset — it fires once, l.lostInThoughtTimeout
	// after the request starts, and cancels. See defaultLostInThought.
	var lostInThought atomic.Bool
	if l.lostInThoughtTimeout > 0 {
		hardStop := time.AfterFunc(l.lostInThoughtTimeout, func() {
			lostInThought.Store(true)
			cancel()
		})
		defer hardStop.Stop()
	}

	resp, err := l.post(reqCtx, "/v1/chat/completions", body)
	if err != nil {
		if lostInThought.Load() {
			return errLostInThought(l.lostInThoughtTimeout)
		}
		if timedOut.Load() {
			return fmt.Errorf("llama: backend went silent for %s before responding — it may have crashed or run out of memory", l.idleTimeout)
		}
		return err
	}
	defer resp.Body.Close()
	watchdog.Reset(l.idleTimeout) // headers are in; now watch for the stream going quiet

	acc := map[int]*ToolCall{}
	var order []int
	var usage *Usage
	var timings *Timings
	emittedDone := false
	emitDone := func() error {
		if emittedDone {
			return nil
		}
		emittedDone = true
		d := Delta{Done: true, Usage: usage, Timings: timings}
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
			watchdog.Reset(l.idleTimeout) // data is flowing — keep the turn alive
		}
		if data, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data:"); ok {
			data = strings.TrimSpace(data)
			if data == "[DONE]" {
				if err := emitDone(); err != nil {
					return err
				}
				break
			}
			cd, perr := parseChatChunk(data)
			if perr != nil {
				return fmt.Errorf("llama: parse stream chunk: %w", perr)
			}
			if cd.content != "" || cd.reasoning != "" {
				if err := fn(Delta{Content: cd.content, Reasoning: cd.reasoning}); err != nil {
					return err
				}
			}
			for _, f := range cd.toolFrags {
				tc := acc[f.index]
				if tc == nil {
					tc = &ToolCall{Type: "function"}
					acc[f.index] = tc
					order = append(order, f.index)
				}
				if f.id != "" {
					tc.ID = f.id
				}
				if f.name != "" {
					tc.Function.Name = f.name
				}
				tc.Function.Arguments += f.args
			}
			if cd.timings != nil {
				timings = cd.timings
			}
			if cd.usage != nil {
				usage = cd.usage
				if err := emitDone(); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if lostInThought.Load() {
				return errLostInThought(l.lostInThoughtTimeout)
			}
			if timedOut.Load() {
				return fmt.Errorf("llama: backend went silent for %s — it may have crashed or run out of memory", l.idleTimeout)
			}
			return fmt.Errorf("llama: read stream: %w", readErr)
		}
	}
	if !emittedDone {
		return emitDone()
	}
	return nil
}

type chunkData struct {
	content   string
	reasoning string
	toolFrags []toolFrag
	usage     *Usage
	timings   *Timings
}

type toolFrag struct {
	index int
	id    string
	name  string
	args  string
}

func parseChatChunk(data string) (chunkData, error) {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
		Timings *struct {
			PromptN            int     `json:"prompt_n"`
			PromptPerSecond    float64 `json:"prompt_per_second"`
			PredictedN         int     `json:"predicted_n"`
			PredictedPerSecond float64 `json:"predicted_per_second"`
		} `json:"timings"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return chunkData{}, err
	}
	var cd chunkData
	if len(chunk.Choices) > 0 {
		c := chunk.Choices[0]
		cd.content = c.Delta.Content
		cd.reasoning = c.Delta.ReasoningContent
		for _, tc := range c.Delta.ToolCalls {
			cd.toolFrags = append(cd.toolFrags, toolFrag{
				index: tc.Index,
				id:    tc.ID,
				name:  tc.Function.Name,
				args:  tc.Function.Arguments,
			})
		}
	}
	if chunk.Usage != nil {
		cd.usage = &Usage{
			PromptTokens:     chunk.Usage.PromptTokens,
			CompletionTokens: chunk.Usage.CompletionTokens,
			TotalTokens:      chunk.Usage.TotalTokens,
		}
	}
	if chunk.Timings != nil {
		cd.timings = &Timings{
			PromptN:          chunk.Timings.PromptN,
			PromptPerSecond:  chunk.Timings.PromptPerSecond,
			PredictN:         chunk.Timings.PredictedN,
			PredictPerSecond: chunk.Timings.PredictedPerSecond,
		}
	}
	return cd, nil
}

func toolsWire(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		fn := map[string]any{"name": t.Name, "description": t.Description}
		if len(t.Parameters) > 0 {
			fn["parameters"] = t.Parameters
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

func (l *LlamaCppNative) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	l.mu.RLock()
	base, token := l.baseURL, l.token
	l.mu.RUnlock()
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

func (l *LlamaCppNative) post(ctx context.Context, path string, body any) (*http.Response, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := l.newRequest(ctx, http.MethodPost, path, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	return l.do(req)
}

func (l *LlamaCppNative) getJSON(ctx context.Context, path string, out any) error {
	req, err := l.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	resp, err := l.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeJSON(resp, path, out)
}

func (l *LlamaCppNative) postJSON(ctx context.Context, path string, body, out any) error {
	resp, err := l.post(ctx, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeJSON(resp, path, out)
}

func decodeJSON(resp *http.Response, path string, out any) error {
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("llama: decode %s: %w", path, err)
	}
	return nil
}

func (l *LlamaCppNative) do(req *http.Request) (*http.Response, error) {
	resp, err := l.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("llama: %s %s: %w", req.Method, req.URL.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("llama: %s %s: status %d: %s",
			req.Method, req.URL.Path, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return resp, nil
}
