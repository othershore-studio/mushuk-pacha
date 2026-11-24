// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/lcpptest"
	"github.com/othershore-studio/mushuk-pacha/internal/run"
)

// a scripted tool-call stream in the real fragmented wire shape.
func toolSSE(id, name, args string) string {
	esc := strings.ReplaceAll(args, `"`, `\"`)
	return "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"" + id +
		"\",\"type\":\"function\",\"function\":{\"name\":\"" + name + "\",\"arguments\":\"" + esc + "\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3,\"total_tokens\":13}}\n\n" +
		"data: [DONE]\n"
}

// The whole loop, GPU-free: the model recalls (cognitive → turn continues) then
// moves east (world-action → turn commits). Exercises dispatch, both logs, and
// store-or-lose.
func TestRun_RecallThenMove(t *testing.T) {
	srv := lcpptest.NewServerScript(
		toolSSE("c1", "recall", `{"query":"stone"}`),
		toolSSE("c2", "move", `{"direction":"east"}`),
	) // after these, the fake repeats the last (move)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{
		Seed: 1, MaxTurns: 2, ResetEvery: 1, TurnDelay: 0, Dir: dir, Quiet: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	r.Close()

	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	for _, want := range []string{`"event":"start"`, `"event":"turn"`, `"event":"reset"`, `"event":"end"`, `"tool":"recall"`, `"tool":"move"`} {
		if !strings.Contains(trace, want) {
			t.Errorf("trace.jsonl missing %s\n---\n%s", want, trace)
		}
	}
	// ground-truth vs perceived both present.
	if !strings.Contains(trace, `"world"`) || !strings.Contains(trace, `"percept"`) {
		t.Error("trace.jsonl must carry both world (ground truth) and percept")
	}

	raw := readFile(t, filepath.Join(dir, "raw.jsonl"))
	if lines := countLines(raw); lines < 2 {
		t.Errorf("raw.jsonl should have >=2 exchanges, got %d", lines)
	}

	if _, err := os.Stat(filepath.Join(dir, "khipu.json")); err != nil {
		t.Errorf("khipu snapshot not saved: %v", err)
	}
}

// An unknown (hallucinated) tool is rejected coherently and flagged, and the run
// doesn't hang (the cognitive cap ends the turn).
func TestRun_HallucinatedToolFlagged(t *testing.T) {
	srv := lcpptest.NewServerScript(toolSSE("c1", "teleport", `{"to":"the castle"}`))
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, MaxTurns: 1, CognitiveCap: 3, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, `"unknown_tool"`) {
		t.Errorf("a hallucinated tool must be flagged unknown_tool:\n%s", trace)
	}
	if !strings.Contains(trace, `"dithered"`) {
		t.Errorf("repeated non-action should hit the cognitive cap (dithered):\n%s", trace)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func countLines(s string) int {
	n := 0
	for _, ln := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.TrimSpace(ln) != "" {
			n++
		}
	}
	return n
}
