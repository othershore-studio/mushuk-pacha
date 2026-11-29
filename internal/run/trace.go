// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

// runManifest is run.json: a per-run descriptor written once at start. It carries the
// run's identity + config AND the static world Layout (the map), so a viewer can draw
// the real terrain and a multi-run watcher can discover+summarize each run folder
// without parsing the whole trace. One file per run folder (no shared-writer contention).
type runManifest struct {
	Run          string       `json:"run"`
	Model        string       `json:"model"`
	NCtx         int          `json:"n_ctx,omitempty"`
	Seed         int64        `json:"seed"`
	Temp         float64      `json:"temp"`
	Think        string       `json:"think,omitempty"`
	Effort       string       `json:"effort,omitempty"`
	Assert       string       `json:"assert,omitempty"`
	NoAutoInject bool         `json:"no_auto_inject,omitempty"`
	ArrivalCue   bool         `json:"arrival_cue,omitempty"`
	Backpack     bool         `json:"backpack,omitempty"`
	EmergentGoal bool         `json:"emergent_goal,omitempty"`
	KhipuOff     bool         `json:"khipu_off,omitempty"`
	Started      string       `json:"started"`
	Layout       world.Layout `json:"layout"`
}

// writeRunManifest writes run.json to the run directory. Best-effort: a failure is
// reported once to stderr and never aborts the run (the logs are what matter).
func writeRunManifest(dir string, m runManifest) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "run.json"), b, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "mushuk: run.json write failed (continuing): %v\n", err)
	}
}

// jsonlWriter appends JSON records, one per line. Best-effort: a write error is
// reported once to stderr and never fails a turn (the run matters more than a
// log line). Append-only and never rewritten — the logs are immutable history.
type jsonlWriter struct {
	mu   sync.Mutex
	f    *os.File
	warn bool
}

func newJSONL(path string) (*jsonlWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &jsonlWriter{f: f}, nil
}

func (w *jsonlWriter) write(v any) {
	if w == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.f.Write(append(b, '\n')); err != nil && !w.warn {
		w.warn = true
		fmt.Fprintf(os.Stderr, "mushuk: log write failed (continuing): %v\n", err)
	}
}

func (w *jsonlWriter) Close() {
	if w != nil && w.f != nil {
		_ = w.f.Close()
	}
}

// --- trace.jsonl: the structured instrument, one record per turn/event ---

// traceRecord separates the engine's GROUND TRUTH (World) from the Wawa's
// PERCEIVED slice (Percept) — the gap is the whole experiment.
type traceRecord struct {
	Run     string          `json:"run"`
	Seed    int64           `json:"seed"`
	Turn    int             `json:"turn"`
	Event   string          `json:"event"` // start | turn | reset | target | end
	T       string          `json:"t"`     // wall-clock (provenance only)
	World   *worldState     `json:"world,omitempty"`
	Percept *perceptState   `json:"percept,omitempty"`
	Acts    []actRecord     `json:"acts,omitempty"`
	Model   *modelInfo      `json:"model,omitempty"`
	Config  *resolvedConfig `json:"config,omitempty"` // "start" only
	Trial   *trialInfo      `json:"trial,omitempty"`  // "trial" events
	Note    string          `json:"note,omitempty"`
}

// trialInfo records one episode's turns-to-target (the navigation curve).
type trialInfo struct {
	N        int     `json:"n"`
	Turns    int     `json:"turns"`
	Reached  bool    `json:"reached"`
	Moves    int     `json:"moves"`
	Revisits int     `json:"revisits"`
	RevisitRate float64 `json:"revisit_rate"` // revisits / moves — the direct "using spatial memory?" metric
	KeyTurn  int     `json:"key_turn,omitempty"` // quest: turn (within the trial) the key was taken; 0 = never. Return leg = turns - key_turn.
}

type worldState struct {
	Pos      [2]int  `json:"pos"`
	Target   *[2]int `json:"target,omitempty"`
	AtTarget bool    `json:"at_target"`
	Energy   int     `json:"energy"`
	HasKey   bool    `json:"has_key,omitempty"` // quest: the Wawa is carrying the key (return leg in progress)
	Mission  string  `json:"mission,omitempty"` // the active mission's ID (the MissionLog's current objective)
}

type perceptState struct {
	Prompt    string   `json:"prompt"`     // the exact neutral text the Wawa read
	MenuOrder []string `json:"menu_order"` // the shuffled action labels as shown
	Recalled  []string `json:"recalled"`   // names of the auto-injected memories
}

// actRecord is one tool the Wawa used this turn (the structured act; raw.jsonl
// has the byte-level detail).
type actRecord struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args,omitempty"`
	Result string          `json:"result,omitempty"`
	Flag   string          `json:"flag,omitempty"` // agency-gap / world-integrity tag
}

type modelInfo struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TokPerSec        float64 `json:"tok_s,omitempty"`
	Exchanges        int     `json:"exchanges"` // model round-trips this turn
}

type resolvedConfig struct {
	URL        string `json:"url"`
	Model      string `json:"model"`
	NCtx       int    `json:"n_ctx"`
	Seed       int64   `json:"seed"`
	Temp       float64 `json:"temp"`
	MaxTurns   int     `json:"max_turns"`
	Trials     int    `json:"trials"`
	ResetEvery int    `json:"reset_every"`
	CogCap     int    `json:"cognitive_cap"`
	KhipuOff     bool   `json:"khipu_off"`
	NoAutoInject bool   `json:"no_auto_inject,omitempty"` // "make read a verb": Khipu on but no ambient surfacing
	Assert       string `json:"assert,omitempty"`         // assertiveness level of the lazy self-model prompt (low|med|high)
	ArrivalCue   bool   `json:"arrival_cue,omitempty"`    // percept cue stating the agent is back at the device with the key
	AblateAt   int    `json:"ablate_at_trial,omitempty"`
	Thinking   string `json:"thinking,omitempty"` // "", "on", or "off" — the model's thinking switch for this run
	Effort     string `json:"effort,omitempty"`   // reasoning_effort level (low/medium/xhigh), for models with graded thinking
}

// --- raw.jsonl: the model's ACTUAL output, one record per model exchange ---

type rawRecord struct {
	Run      string      `json:"run"`
	Turn     int         `json:"turn"`
	Exchange int         `json:"exchange"`
	T        string      `json:"t"`
	Request  rawRequest  `json:"request"`
	Response rawResponse `json:"response"`
	Flags    []string    `json:"flags,omitempty"`
}

type rawRequest struct {
	Messages []rawMsg `json:"messages"`
	Tools    []string `json:"tools"` // names offered
}

type rawMsg struct {
	Role      string `json:"role"`
	Content   string `json:"content,omitempty"`
	ToolCalls string `json:"tool_calls,omitempty"` // summarized name(args)…
	ToolForID string `json:"tool_for,omitempty"`   // tool-result: which call id
}

type rawResponse struct {
	Content   string        `json:"content,omitempty"`
	Reasoning string        `json:"reasoning,omitempty"`
	ToolCalls []rawToolCall `json:"tool_calls,omitempty"`
	Error     string        `json:"error,omitempty"`
}

type rawToolCall struct {
	Name string `json:"name"`
	Args string `json:"args"`
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

// summarizeMessages renders the conversation faithfully but compactly for raw.jsonl.
func summarizeMessages(msgs []backend.Message) []rawMsg {
	out := make([]rawMsg, 0, len(msgs))
	for _, m := range msgs {
		rm := rawMsg{Role: string(m.Role), Content: m.Content, ToolForID: m.ToolCallID}
		for i, tc := range m.ToolCalls {
			if i > 0 {
				rm.ToolCalls += "; "
			}
			rm.ToolCalls += tc.Function.Name + "(" + tc.Function.Arguments + ")"
		}
		out = append(out, rm)
	}
	return out
}
