// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package backend

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseEvent formats one Messages-API Server-Sent Event: an event: line, a data: line
// with the JSON payload, then a blank line.
func sseEvent(payload map[string]any) string {
	b, _ := json.Marshal(payload)
	typ, _ := payload["type"].(string)
	return "event: " + typ + "\ndata: " + string(b) + "\n\n"
}

func msgStart(inTok int) string {
	return sseEvent(map[string]any{"type": "message_start", "message": map[string]any{
		"role": "assistant", "usage": map[string]any{"input_tokens": inTok, "output_tokens": 0}}})
}

func msgEnd(stop string, outTok int) string {
	return sseEvent(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": outTok}}) +
		sseEvent(map[string]any{"type": "message_stop"})
}

// fakeAnthropic starts an in-process /v1/messages server that replays the given SSE body
// and records the last request. Returns the backend wired to it and a func to read the
// captured request body.
func fakeAnthropic(t *testing.T, sse string) (*Anthropic, func() []byte) {
	t.Helper()
	var last []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sse))
	}))
	t.Cleanup(srv.Close)
	a := NewAnthropic("test-key",
		WithAnthropicBaseURL(srv.URL),
		WithAnthropicHTTPClient(srv.Client()),
		WithAnthropicModel("claude-haiku-5-5"))
	return a, func() []byte { return last }
}

func collect(t *testing.T, a *Anthropic, req ChatRequest) (text, reasoning string, done Delta) {
	t.Helper()
	err := a.ChatStream(context.Background(), req, func(d Delta) error {
		text += d.Content
		reasoning += d.Reasoning
		if d.Done {
			done = d
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	return text, reasoning, done
}

func TestAnthropicChatStreamThinkingAndText(t *testing.T) {
	sse := msgStart(42) +
		sseEvent(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": ""}}) +
		sseEvent(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "The user wants the weather."}}) +
		sseEvent(map[string]any{"type": "content_block_stop", "index": 0}) +
		sseEvent(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "text", "text": ""}}) +
		sseEvent(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "Hello."}}) +
		sseEvent(map[string]any{"type": "content_block_stop", "index": 1}) +
		msgEnd("end_turn", 7)
	a, _ := fakeAnthropic(t, sse)

	text, reasoning, done := collect(t, a, ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if text != "Hello." {
		t.Errorf("text = %q, want %q", text, "Hello.")
	}
	if reasoning != "The user wants the weather." {
		t.Errorf("reasoning = %q", reasoning)
	}
	if done.Usage == nil || done.Usage.PromptTokens != 42 || done.Usage.CompletionTokens != 7 {
		t.Errorf("usage = %+v, want in=42 out=7", done.Usage)
	}
	if done.Usage.TotalTokens != 49 {
		t.Errorf("total = %d, want 49", done.Usage.TotalTokens)
	}
}

func TestAnthropicChatStreamToolUse(t *testing.T) {
	sse := msgStart(10) +
		sseEvent(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_1", "name": "act", "input": map[string]any{}}}) +
		sseEvent(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"action":`}}) +
		sseEvent(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `"move_east"}`}}) +
		sseEvent(map[string]any{"type": "content_block_stop", "index": 0}) +
		msgEnd("tool_use", 5)
	a, lastReq := fakeAnthropic(t, sse)

	emptyObj := json.RawMessage(`{"type":"object"}`)
	_, _, done := collect(t, a, ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "go"}},
		Tools:    []ToolDef{{Name: "act", Description: "act", Parameters: emptyObj}},
	})
	if len(done.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(done.ToolCalls))
	}
	tc := done.ToolCalls[0]
	if tc.ID != "toolu_1" || tc.Function.Name != "act" {
		t.Errorf("tool call id/name = %q/%q", tc.ID, tc.Function.Name)
	}
	if tc.Function.Arguments != `{"action":"move_east"}` {
		t.Errorf("assembled args = %q", tc.Function.Arguments)
	}
	// The request must carry the tool with an input_schema.
	var body map[string]any
	if err := json.Unmarshal(lastReq(), &body); err != nil {
		t.Fatalf("request body: %v", err)
	}
	if _, ok := body["tools"]; !ok {
		t.Errorf("request missing tools")
	}
	if body["model"] != "claude-haiku-5-5" {
		t.Errorf("model = %v", body["model"])
	}
}

func TestToAnthropicMessages(t *testing.T) {
	system, out, err := toAnthropicMessages([]Message{
		{Role: RoleSystem, Content: "You are the Wawa."},
		{Role: RoleUser, Content: "Where am I?"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "t1", Function: FunctionCall{Name: "recall", Arguments: `{"q":"home"}`}}}},
		{Role: RoleTool, ToolCallID: "t1", Content: "you are home"},
	})
	if err != nil {
		t.Fatalf("toAnthropicMessages: %v", err)
	}
	if system != "You are the Wawa." {
		t.Errorf("system = %q", system)
	}
	// user, assistant(tool_use), user(tool_result) — the tool result lifts into a user msg.
	if len(out) != 3 {
		t.Fatalf("messages = %d, want 3: %+v", len(out), out)
	}
	if out[0].Role != "user" || out[1].Role != "assistant" || out[2].Role != "user" {
		t.Errorf("roles = %q/%q/%q", out[0].Role, out[1].Role, out[2].Role)
	}
	tu, ok := out[1].Content[0].(anthropicToolUseBlock)
	if !ok || tu.Type != "tool_use" || tu.Name != "recall" {
		t.Errorf("assistant block = %+v", out[1].Content[0])
	}
	tr, ok := out[2].Content[0].(anthropicToolResultBlock)
	if !ok || tr.Type != "tool_result" || tr.ToolUseID != "t1" || tr.Content != "you are home" {
		t.Errorf("tool_result block = %+v", out[2].Content[0])
	}
}

func TestToAnthropicMessagesMergesAdjacent(t *testing.T) {
	// Two tool results in a row must merge into ONE user message (strict alternation).
	_, out, err := toAnthropicMessages([]Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "a", Function: FunctionCall{Name: "x", Arguments: ""}},
			{ID: "b", Function: FunctionCall{Name: "y", Arguments: ""}}}},
		{Role: RoleTool, ToolCallID: "a", Content: "ra"},
		{Role: RoleTool, ToolCallID: "b", Content: "rb"},
	})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("messages = %d, want 3 (user, assistant, merged-user)", len(out))
	}
	if len(out[2].Content) != 2 {
		t.Errorf("merged user tool_results = %d, want 2", len(out[2].Content))
	}
	// Empty-arg tool_use must serialize input as {} (not empty), which the API requires.
	if !strings.Contains(string(mustJSON(t, out[1].Content[0])), `"input":{}`) {
		t.Errorf("empty tool_use input not normalized to {}: %s", mustJSON(t, out[1].Content[0]))
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
