// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package taita builds the inference backend from the environment. The homelab
// Taita gateway URL (e.g. http://yuki:8788) and any bearer token live in the
// environment at run time, never in the repo — so the source stays generic and
// public-capable (same rule as llaminGO).
package taita

import (
	"os"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
)

// DefaultURL is the generic fallback when MUSHUK_URL is unset. It is intentionally
// localhost, not a homelab host: set MUSHUK_URL=http://yuki:8788 in the shell.
const DefaultURL = "http://localhost:8080"

// FromEnv returns a backend pointed at MUSHUK_URL (default DefaultURL) with a
// bearer token from MUSHUK_TOKEN when set, plus the resolved URL for display.
func FromEnv(opts ...backend.Option) (*backend.LlamaCppNative, string) {
	url := os.Getenv("MUSHUK_URL")
	if url == "" {
		url = DefaultURL
	}
	if tok := os.Getenv("MUSHUK_TOKEN"); tok != "" {
		opts = append(opts, backend.WithToken(tok))
	}
	return backend.New(url, opts...), url
}

// Anthropic builds the opt-in Claude backend for cross-model experiments, reading the API
// key from ANTHROPIC_API_KEY. model selects the Claude model (e.g. "claude-haiku-5-5", or a
// Sonnet/Opus when the experiment needs more capability). Returns the backend and a display
// label. The key is read here and never persisted in the repo (same rule as the Taita URL).
// A Claude connection leaves the machine — this is a deliberate, explicit non-local path.
func Anthropic(model string) (*backend.Anthropic, string) {
	key := os.Getenv("ANTHROPIC_API_KEY")
	be := backend.NewAnthropic(key, backend.WithAnthropicModel(model))
	return be, "anthropic:" + be.Model()
}

