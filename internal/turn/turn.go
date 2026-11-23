// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package turn is the single seam the world-loop drives the model through: one
// chat turn in, the assistant's text plus any assembled tool calls out. It is
// deliberately tiny and pure (no IO of its own) so the whole loop is testable
// GPU-free against internal/lcpptest. The world engine — not a human — composes
// the messages; the model's "reply" is a tool call the engine will adjudicate.
package turn

import (
	"context"
	"strings"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
)

// Result is the outcome of one model turn.
type Result struct {
	Text      string             // assembled assistant text
	Reasoning string             // assembled reasoning ("thinking"), when the model emits it
	ToolCalls []backend.ToolCall // assembled tool calls, delivered on the terminal delta
	Usage     *backend.Usage     // authoritative token accounting, when reported
	Timings   *backend.Timings   // generation speed, when reported
}

// Ask runs exactly one chat turn against be. It streams msgs (and any tools) to
// the backend, accumulates the assistant text/reasoning, and returns the tool
// calls the model requested (assembled on the terminal delta). onToken, when
// non-nil, is called with each content fragment as it streams — the CLI uses it
// to render the turn live; tests pass nil.
func Ask(ctx context.Context, be backend.Backend, msgs []backend.Message, tools []backend.ToolDef, onToken func(string)) (Result, error) {
	var r Result
	var text, reason strings.Builder
	err := be.ChatStream(ctx, backend.ChatRequest{Messages: msgs, Tools: tools}, func(d backend.Delta) error {
		if d.Content != "" {
			text.WriteString(d.Content)
			if onToken != nil {
				onToken(d.Content)
			}
		}
		if d.Reasoning != "" {
			reason.WriteString(d.Reasoning)
		}
		if d.Done {
			r.ToolCalls = d.ToolCalls
			r.Usage = d.Usage
			r.Timings = d.Timings
		}
		return nil
	})
	r.Text = text.String()
	r.Reasoning = reason.String()
	return r, err
}
