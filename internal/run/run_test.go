// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/lcpptest"
	"github.com/othershore-studio/mushuk-pacha/internal/run"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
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

// Two full trials on the tiny island (5 moves each to the spire), with an
// ablation scheduled before trial 2. Exercises the navigation curve: trial
// events with turns-to-target, respawn, and the ablation boundary.
func TestRun_TrialsAndAblation(t *testing.T) {
	path := []string{"east", "east", "east", "south", "south"} // (1,1) → spire (4,3)
	var script []string
	for i := 0; i < 2; i++ { // two trials' worth
		for j, d := range path {
			script = append(script, toolSSE("m", "move", `{"direction":"`+d+`"}`))
			_ = j
		}
	}
	srv := lcpptest.NewServerScript(script...)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{
		Seed: 1, Trials: 2, MaxTurns: 30, AblateAtTrial: 2,
		WorldTmpl: "", // DefaultIsland (tiny) via empty → default
		Dir:       dir, Quiet: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if n := strings.Count(trace, `"event":"trial"`); n != 2 {
		t.Errorf("want 2 trial events, got %d\n%s", n, trace)
	}
	if !strings.Contains(trace, `"reached":true`) || !strings.Contains(trace, `"turns":5`) {
		t.Errorf("trials should report reached in 5 turns:\n%s", trace)
	}
	if !strings.Contains(trace, `"event":"ablation"`) {
		t.Errorf("ablation before trial 2 should be logged:\n%s", trace)
	}
}

// Auto-journal: the engine writes a place-node on each NEW cell, and revisits
// are counted (the revisit-rate metric). Tests memory-utility without initiative.
func TestRun_AutoJournal(t *testing.T) {
	srv := lcpptest.NewServerScript(
		toolSSE("a", "move", `{"direction":"east"}`),  // new cell → journaled
		toolSSE("b", "move", `{"direction":"east"}`),  // new cell → journaled
		toolSSE("c", "move", `{"direction":"west"}`),  // revisit
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 3, AutoJournal: true, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	khipu := readFile(t, filepath.Join(dir, "khipu.json"))
	if strings.Count(khipu, `"place-`) < 2 {
		t.Errorf("auto-journal should have recorded place-nodes:\n%s", khipu)
	}
	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, `"revisit_rate"`) || !strings.Contains(trace, `"revisits":1`) {
		t.Errorf("trial should report revisit-rate with 1 revisit:\n%s", trace)
	}
}

// recall_nearby returns, per adjacent cell, what the Khipu holds — "you have been
// there" for a journaled neighbor, "you do not recall" otherwise (directional,
// memory-sourced, agent-initiated). Here auto-journal fills the map as it moves.
func TestRun_RecallNearby(t *testing.T) {
	srv := lcpptest.NewServerScript(
		toolSSE("1", "move", `{"direction":"east"}`),   // (1,1)→(2,1) journaled
		toolSSE("2", "move", `{"direction":"east"}`),   // (2,1)→(3,1) journaled
		toolSSE("3", "recall_nearby", `{}`),            // at (3,1): west journaled, east not
		toolSSE("4", "move", `{"direction":"east"}`),   // then move (ends the turn)
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 4, AutoJournal: true, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, `"recall_nearby"`) {
		t.Fatalf("recall_nearby should appear as an act:\n%s", trace)
	}
	if !strings.Contains(trace, "you have been there") || !strings.Contains(trace, "you do not recall") {
		t.Errorf("recall_nearby should report known + unknown neighbors:\n%s", trace)
	}
}

// The retrieval fix: a recorded note resurfaces by MEANING (content tags +
// goal-in-cue), not only when adjacent to where it was stored. Here the Wawa
// records a goal-relevant note, then moves away — and it still "comes to mind".
func TestRun_SemanticRecallAfterMovingAway(t *testing.T) {
	note := "the far corner by the water holds the tall stone"
	srv := lcpptest.NewServerScript(
		toolSSE("1", "remember_here", `{"note":"`+note+`"}`), // cognitive → turn continues
		toolSSE("2", "move", `{"direction":"east"}`),         // ends turn 1 (now at 2,1)
		toolSSE("3", "move", `{"direction":"east"}`),         // turn 2 (away from where it stored)
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 3, WorldTmpl: world.BigIsland, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	// In a turn AFTER it was stored, the note surfaces in the prompt ("Comes to mind").
	var surfacedLater bool
	for _, ln := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "trace.jsonl"))), "\n") {
		var rec struct {
			Turn    int `json:"turn"`
			Percept *struct {
				Prompt string `json:"prompt"`
			} `json:"percept"`
		}
		_ = json.Unmarshal([]byte(ln), &rec)
		if rec.Turn >= 1 && rec.Percept != nil && strings.Contains(rec.Percept.Prompt, "Comes to mind") && strings.Contains(rec.Percept.Prompt, "water holds the tall stone") {
			surfacedLater = true
		}
	}
	if !surfacedLater {
		t.Error("a goal-relevant note should resurface by meaning after moving away (content tags + goal cue)")
	}
}

// "Make read a verb": with -no-auto-inject the SAME remember-then-move script that
// surfaces in TestRun_SemanticRecallAfterMovingAway must surface NOTHING — memory
// stops being ambient. But the recall VERBS stay offered (the only path to memory
// now) and the self-model prompt switches to the lazy frame. The contrast between
// this test and the one above is the whole mechanism.
func TestRun_NoAutoInject(t *testing.T) {
	note := "the far corner by the water holds the tall stone"
	srv := lcpptest.NewServerScript(
		toolSSE("1", "remember_here", `{"note":"`+note+`"}`),
		toolSSE("2", "move", `{"direction":"east"}`),
		toolSSE("3", "move", `{"direction":"east"}`),
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 3, WorldTmpl: world.BigIsland, NoAutoInject: true, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	// No memory is ever auto-surfaced, on any turn.
	for _, ln := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "trace.jsonl"))), "\n") {
		var rec struct {
			Percept *struct {
				Prompt   string   `json:"prompt"`
				Recalled []string `json:"recalled"`
			} `json:"percept"`
		}
		_ = json.Unmarshal([]byte(ln), &rec)
		if rec.Percept == nil {
			continue
		}
		if strings.Contains(rec.Percept.Prompt, "Comes to mind") {
			t.Errorf("no-auto-inject must not auto-surface memory into the prompt:\n%s", rec.Percept.Prompt)
		}
		if len(rec.Percept.Recalled) > 0 {
			t.Errorf("no-auto-inject must record no auto-recalled nodes, got %v", rec.Percept.Recalled)
		}
	}

	raw := readFile(t, filepath.Join(dir, "raw.jsonl"))
	// The recall verbs remain the agent's (now sole) path to memory.
	if !strings.Contains(raw, `"recall"`) {
		t.Errorf("no-auto-inject must still offer the recall verb:\n%s", raw)
	}
	// The self-model prompt matches the lazy regime (recall is an act; context resets).
	if !strings.Contains(raw, "recall it when you need it") {
		t.Errorf("no-auto-inject must ship the lazy-memory system prompt")
	}
	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, `"no_auto_inject":true`) {
		t.Errorf("start config should record no_auto_inject:\n%s", trace)
	}
}

// A deliberate recall is carried ONE turn forward ("You recently recalled: …"),
// so its result survives the no-context wipe for the next decision — then clears.
func TestRun_RecallCarriesOneTurn(t *testing.T) {
	srv := lcpptest.NewServerScript(
		toolSSE("1", "remember_here", `{"note":"the tall stone is past the water"}`), // store (cognitive)
		toolSSE("2", "recall", `{"query":"stone"}`),                                   // recall it (cognitive → sets carry)
		toolSSE("3", "move", `{"direction":"east"}`),                                  // ends turn 1
		toolSSE("4", "move", `{"direction":"east"}`),                                  // turn 2
		toolSSE("5", "move", `{"direction":"south"}`),                                 // turn 3
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 3, WorldTmpl: world.BigIsland, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	var carriedOnce, clearedAfter bool
	for _, ln := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "trace.jsonl"))), "\n") {
		var rec struct {
			Turn    int `json:"turn"`
			Percept *struct {
				Prompt string `json:"prompt"`
			} `json:"percept"`
		}
		_ = json.Unmarshal([]byte(ln), &rec)
		if rec.Percept == nil {
			continue
		}
		recent := strings.Contains(rec.Percept.Prompt, "You recently recalled")
		if rec.Turn == 1 && recent {
			carriedOnce = true // turn 2 (index 1) sees turn-1's recall
		}
		if rec.Turn == 2 && !recent {
			clearedAfter = true // turn 3: the echo has cleared (1-turn only)
		}
	}
	if !carriedOnce {
		t.Error("a recall should carry into the NEXT turn's prompt")
	}
	if !clearedAfter {
		t.Error("the recall echo should clear after one turn (not permanent)")
	}
}

// set_heading persists across MANY turns (the throughline), unlike the 1-turn
// recall carry — it's shown every turn until the Wawa changes it.
func TestRun_HeadingPersists(t *testing.T) {
	srv := lcpptest.NewServerScript(
		toolSSE("1", "set_heading", `{"plan":"head east to the far shore"}`), // cognitive
		toolSSE("2", "move", `{"direction":"east"}`),                          // ends turn 1
		toolSSE("3", "move", `{"direction":"east"}`),                          // turn 2
		toolSSE("4", "move", `{"direction":"south"}`),                         // turn 3
	)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 3, WorldTmpl: world.BigIsland, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	withPlan := 0
	for _, ln := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "trace.jsonl"))), "\n") {
		var rec struct {
			Percept *struct {
				Prompt string `json:"prompt"`
			} `json:"percept"`
		}
		_ = json.Unmarshal([]byte(ln), &rec)
		if rec.Percept != nil && strings.Contains(rec.Percept.Prompt, "Your plan: head east to the far shore") {
			withPlan++
		}
	}
	if withPlan < 2 {
		t.Errorf("the plan should persist across multiple turns (got %d), not a 1-turn echo", withPlan)
	}
}

// Engine error-monitoring: repeatedly trying a move that goes nowhere surfaces a
// nudge to reconsider — the self-correction the 12B doesn't do on its own.
func TestRun_StuckNudge(t *testing.T) {
	// A boxed cell: every direction is water, so any move is blocked.
	srv := lcpptest.NewServerScript(toolSSE("1", "move", `{"direction":"north"}`)) // fake repeats it
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 6, WorldTmpl: "~~~\n~@~\n~~~", Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, "tried to move north several times and cannot") {
		t.Errorf("after repeated stuck moves, a reconsider-nudge should appear:\n%s", trace)
	}
}

// The Khipu-off control offers no memory tools (context-only).
func TestRun_KhipuOff(t *testing.T) {
	srv := lcpptest.NewServerScript(toolSSE("m", "move", `{"direction":"east"}`))
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 2, KhipuOff: true, Dir: dir, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	raw := readFile(t, filepath.Join(dir, "raw.jsonl"))
	if strings.Contains(raw, `"recall"`) || strings.Contains(raw, `"remember"`) {
		t.Errorf("khipu-off must not offer memory tools:\n%s", raw)
	}
	if !strings.Contains(raw, `"move"`) {
		t.Errorf("move should still be offered:\n%s", raw)
	}
	trace := readFile(t, filepath.Join(dir, "trace.jsonl"))
	if !strings.Contains(trace, `"khipu_off":true`) {
		t.Errorf("start config should record khipu_off:\n%s", trace)
	}
}

// Default (no cross-turn context): each turn's request is fresh (system + the
// current senses), so message count stays bounded across turns — the Khipu is
// the only thing carrying across turns. With -keep-context it would grow.
func TestRun_NoContextStaysBounded(t *testing.T) {
	var script []string
	for i := 0; i < 4; i++ {
		d := "east"
		if i%2 == 1 {
			d = "west"
		}
		script = append(script, toolSSE("m", "move", `{"direction":"`+d+`"}`))
	}
	srv := lcpptest.NewServerScript(script...)
	defer srv.Close()
	be := backend.New(srv.URL, backend.WithHTTPClient(&http.Client{}))

	dir := t.TempDir()
	r, err := run.New(be, run.Config{Seed: 1, Trials: 1, MaxTurns: 4, Dir: dir, Quiet: true}) // KeepContext defaults false
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.Close()

	maxMsgs := 0
	for _, ln := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "raw.jsonl"))), "\n") {
		var rec struct {
			Request struct {
				Messages []json.RawMessage `json:"messages"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(ln), &rec); err != nil {
			t.Fatal(err)
		}
		if n := len(rec.Request.Messages); n > maxMsgs {
			maxMsgs = n
		}
	}
	// A single-move turn = system + user (+ assistant + tool within the turn) ≤ 4.
	// If context accumulated, turn 4 would carry all prior turns (≫ 4).
	if maxMsgs > 4 {
		t.Errorf("no-context mode should keep requests bounded, got a request with %d messages", maxMsgs)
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
