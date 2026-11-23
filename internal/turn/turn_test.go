// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package turn_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/lcpptest"
	"github.com/othershore-studio/mushuk-pacha/internal/turn"
)

func newBackend(t *testing.T, script ...string) backend.Backend {
	t.Helper()
	srv := lcpptest.NewServerScript(script...)
	t.Cleanup(srv.Close)
	return backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))
}

// TestAsk_PlainText proves the Hello-Taita path: a streamed text reply is
// accumulated, no tool calls.
func TestAsk_PlainText(t *testing.T) {
	be := newBackend(t) // default fixture = a plain text completion
	var streamed string
	r, err := turn.Ask(context.Background(), be,
		[]backend.Message{{Role: backend.RoleUser, Content: "hi"}}, nil,
		func(tok string) { streamed += tok })
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if r.Text == "" {
		t.Fatal("want non-empty assistant text")
	}
	if streamed != r.Text {
		t.Errorf("onToken stream %q != assembled text %q", streamed, r.Text)
	}
	if len(r.ToolCalls) != 0 {
		t.Errorf("want no tool calls, got %d", len(r.ToolCalls))
	}
}

// TestAsk_ToolCall is the Phase-0 de-risk, GPU-free: given a scripted
// fragmented tool-call stream (name + args split across chunks, as a real
// llama-server emits), Ask returns one assembled, parseable tool call. This is
// the exact wire shape the live `mushuk toolcheck` must reproduce against yuki.
func TestAsk_ToolCall(t *testing.T) {
	const toolSSE = `data: {"choices":[{"index":0,"delta":{"role":"assistant"}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"report_status","arguments":"{\"mood\":"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"curious\"}"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25}}

data: [DONE]
`
	be := newBackend(t, toolSSE)
	r, err := turn.Ask(context.Background(), be,
		[]backend.Message{{Role: backend.RoleUser, Content: "how do you feel?"}},
		[]backend.ToolDef{{Name: "report_status", Description: "report your mood"}}, nil)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if len(r.ToolCalls) != 1 {
		t.Fatalf("want 1 tool call, got %d", len(r.ToolCalls))
	}
	tc := r.ToolCalls[0]
	if tc.Function.Name != "report_status" {
		t.Errorf("tool name = %q, want report_status", tc.Function.Name)
	}
	if tc.Function.Arguments != `{"mood":"curious"}` {
		t.Errorf("tool args = %q, want {\"mood\":\"curious\"}", tc.Function.Arguments)
	}
	if r.Usage == nil || r.Usage.TotalTokens != 25 {
		t.Errorf("want usage total 25, got %+v", r.Usage)
	}
}
