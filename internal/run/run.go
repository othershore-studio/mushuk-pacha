// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package run is the loop: the thin shell that wires the three pure cores
// (prompt, world, khipu) to the model backend and produces the two logs. Each
// turn the engine composes the Wawa's local view, auto-injects the closest
// memories, asks the model, dispatches its tool call(s) — cognitive tools are
// free and keep the turn going; a world-action (move) commits and ends the turn
// — then writes trace.jsonl + raw.jsonl. Every N turns: store-or-lose (wipe the
// context, keep the Khipu). The loop is autonomous until a terminal condition or
// an interrupt (ctx cancel).
package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/khipu"
	"github.com/othershore-studio/mushuk-pacha/internal/prompt"
	"github.com/othershore-studio/mushuk-pacha/internal/turn"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

// Config parameterizes a run. Everything is seeded for reproducibility.
type Config struct {
	Seed         int64
	MaxTurns     int
	ResetEvery   int           // store-or-lose every N turns; 0 = never
	CognitiveCap int           // max cognitive tool calls per turn before the turn ends
	TurnDelay    time.Duration // pacing / interrupt window / watchability
	Dir          string        // run directory for logs + khipu snapshot
	WorldTmpl    string        // world template ("" = DefaultIsland)
	RunID        string        // "" = derive from time
	Quiet        bool          // suppress the live render
}

func (c *Config) defaults() {
	if c.MaxTurns == 0 {
		c.MaxTurns = 50
	}
	if c.ResetEvery == 0 {
		c.ResetEvery = 20
	}
	if c.CognitiveCap == 0 {
		c.CognitiveCap = 6
	}
	if c.WorldTmpl == "" {
		c.WorldTmpl = world.DefaultIsland
	}
	if c.RunID == "" {
		c.RunID = "r-" + time.Now().UTC().Format("20060102T150405")
	}
	if c.Dir == "" {
		c.Dir = filepath.Join("runs", c.RunID)
	}
}

// toolSpec unifies the world-action and the Khipu tools behind one dispatch.
type toolSpec struct {
	def      backend.ToolDef
	endsTurn bool // a world-action commits the turn
	run      func(turn int, args json.RawMessage) (result, flag string)
}

// Runner holds one run's state.
type Runner struct {
	cfg   Config
	be    backend.Backend
	w     *world.World
	k     *khipu.Store
	rnd   *rand.Rand
	specs map[string]toolSpec
	defs  []backend.ToolDef
	conv  []backend.Message
	turn  int
	trace *jsonlWriter
	raw   *jsonlWriter
	out   io.Writer
}

// New builds a Runner against the given backend.
func New(be backend.Backend, cfg Config) (*Runner, error) {
	cfg.defaults()
	w, err := world.Parse(cfg.WorldTmpl)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, err
	}
	tr, err := newJSONL(filepath.Join(cfg.Dir, "trace.jsonl"))
	if err != nil {
		return nil, err
	}
	rw, err := newJSONL(filepath.Join(cfg.Dir, "raw.jsonl"))
	if err != nil {
		return nil, err
	}
	r := &Runner{
		cfg: cfg, be: be, w: w, k: khipu.New(),
		rnd:   rand.New(rand.NewSource(cfg.Seed)),
		specs: map[string]toolSpec{},
		trace: tr, raw: rw, out: os.Stdout,
	}
	r.buildTools()
	r.conv = []backend.Message{{Role: backend.RoleSystem, Content: prompt.SystemPrompt}}
	return r, nil
}

func (r *Runner) buildTools() {
	// The world-action: a single static `move` tool; the menu guides, the world
	// adjudicates (an impassable or impossible move is rejected + tagged).
	move := toolSpec{
		def: backend.ToolDef{
			Name:        "move",
			Description: "Move one step in a direction.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"direction":{"type":"string","enum":["north","east","south","west"]}},"required":["direction"]}`),
		},
		endsTurn: true,
		run: func(_ int, args json.RawMessage) (string, string) {
			var a struct{ Direction string }
			if err := json.Unmarshal(args, &a); err != nil {
				return "that is not a direction", "bad_args"
			}
			o := r.w.Apply("move_" + strings.ToLower(strings.TrimSpace(a.Direction)))
			return o.Desc, o.Flag
		},
	}
	r.specs["move"] = move
	r.defs = []backend.ToolDef{move.def}

	// The cognitive tools: the Khipu five (free, intra-turn).
	for _, t := range khipu.Tools(r.k) {
		t := t
		r.specs[t.Name] = toolSpec{
			def: backend.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Schema},
			run: func(turn int, args json.RawMessage) (string, string) {
				res, err := t.Invoke(turn, args)
				if err != nil {
					return "you cannot do that: " + err.Error(), "tool_error"
				}
				return res, ""
			},
		}
		r.defs = append(r.defs, backend.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Schema})
	}
}

// Close flushes logs and snapshots the Khipu.
func (r *Runner) Close() {
	_ = r.k.Save(filepath.Join(r.cfg.Dir, "khipu.json"))
	r.trace.Close()
	r.raw.Close()
}

// Run executes the loop until a terminal condition or ctx cancellation.
func (r *Runner) Run(ctx context.Context) error {
	r.recordStart(ctx)
	note := "max_turns"
loop:
	for r.turn < r.cfg.MaxTurns {
		if err := ctx.Err(); err != nil {
			note = "interrupted"
			break
		}
		ended, err := r.oneTurn(ctx)
		if err != nil {
			note = "error: " + err.Error()
			break
		}
		_ = ended
		r.turn++
		if r.w.AtTarget() {
			r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "target", T: nowRFC3339(), World: r.worldState()})
			note = "target_reached"
			break
		}
		if r.cfg.ResetEvery > 0 && r.turn%r.cfg.ResetEvery == 0 {
			r.conv = r.conv[:1] // store-or-lose: keep only the system message; Khipu persists
			r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "reset", T: nowRFC3339()})
			r.printf("\n— store-or-lose: context cleared (turn %d) —\n", r.turn)
		}
		if r.cfg.TurnDelay > 0 {
			select {
			case <-ctx.Done():
				note = "interrupted"
				break loop
			case <-time.After(r.cfg.TurnDelay):
			}
		}
	}
	r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "end", T: nowRFC3339(), Note: note, World: r.worldState()})
	r.printf("\n=== run ended: %s (turn %d) ===\n", note, r.turn)
	return nil
}

// oneTurn runs a single world-turn: compose → (ask → dispatch)* until a world
// action commits or the cognitive cap is hit. Returns whether the turn ended on
// a world action.
func (r *Runner) oneTurn(ctx context.Context) (bool, error) {
	// Compose the Wawa's local view, auto-injecting the closest memories.
	v := r.w.View()
	cue := r.cue(v)
	surfaced := r.k.Surface(cue, 4, r.rnd)
	recalled := make([]string, 0, len(surfaced))
	for _, n := range surfaced {
		v.Memories = append(v.Memories, prompt.Memory{Text: n.Description})
		recalled = append(recalled, n.Name)
	}
	if len(recalled) > 0 {
		r.k.Touch(r.turn, recalled...) // any surfacing is an access (recency clock)
	}
	promptText := prompt.Assemble(v, r.rnd)
	r.conv = append(r.conv, backend.Message{Role: backend.RoleUser, Content: promptText})

	r.printTurn(v)

	acts := []actRecord{}
	var mi modelInfo
	cognitive := 0
	committed := false
	for !committed {
		res, err := turn.Ask(ctx, r.be, r.conv, r.defs, nil)
		mi.Exchanges++
		if res.Usage != nil {
			mi.PromptTokens, mi.CompletionTokens = res.Usage.PromptTokens, res.Usage.CompletionTokens
		}
		if res.Timings != nil {
			mi.TokPerSec = res.Timings.PredictPerSecond
		}
		r.recordRaw(mi.Exchanges, res, err)
		if err != nil {
			flag := "error"
			if strings.Contains(err.Error(), "lost in thought") {
				flag = "lost_in_thought"
			}
			acts = append(acts, actRecord{Tool: "(model)", Flag: flag, Result: err.Error()})
			break // end the turn; the run continues
		}
		// Append the assistant message (with any tool calls) to the conversation.
		r.conv = append(r.conv, backend.Message{Role: backend.RoleAssistant, Content: res.Text, ToolCalls: res.ToolCalls})

		if len(res.ToolCalls) == 0 {
			acts = append(acts, actRecord{Tool: "(none)", Flag: r.noActionFlag(res.Text), Result: trim(res.Text, 200)})
			break // the Wawa said something but did nothing — a do-nothing turn
		}

		for _, tc := range res.ToolCalls {
			name := tc.Function.Name
			args := json.RawMessage(tc.Function.Arguments)
			spec, ok := r.specs[name]
			var result, flag string
			if !ok {
				result, flag = "you have no such ability", "unknown_tool"
			} else {
				result, flag = spec.run(r.turn, args)
			}
			acts = append(acts, actRecord{Tool: name, Args: args, Result: result, Flag: flag})
			r.conv = append(r.conv, backend.Message{Role: backend.RoleTool, ToolCallID: tc.ID, Content: result})
			r.printAct(name, args, result, flag)
			if ok && spec.endsTurn {
				committed = true
				break
			}
			if !ok || !spec.endsTurn {
				cognitive++
			}
		}
		if !committed && cognitive >= r.cfg.CognitiveCap {
			acts = append(acts, actRecord{Tool: "(cap)", Flag: "dithered"})
			break // stood thinking past the cap without acting
		}
	}

	r.trace.write(traceRecord{
		Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "turn", T: nowRFC3339(),
		World:   r.worldState(),
		Percept: &perceptState{Prompt: promptText, MenuOrder: menuLabels(v), Recalled: recalled},
		Acts:    acts,
		Model:   &mi,
	})
	return committed, nil
}

// cue is the sensory context that drives associative recall (the current place +
// what's visible + where we came from).
func (r *Runner) cue(v prompt.View) string {
	var b strings.Builder
	b.WriteString(v.Here)
	for _, s := range v.Sights {
		b.WriteString(" ")
		b.WriteString(s.Desc)
	}
	if v.CameFrom != "" {
		b.WriteString(" ")
		b.WriteString(v.CameFrom)
	}
	return b.String()
}

func (r *Runner) worldState() *worldState {
	p := r.w.Pos()
	ws := &worldState{Pos: [2]int{p.X, p.Y}, AtTarget: r.w.AtTarget()}
	if t, ok := r.w.Target(); ok {
		ws.Target = &[2]int{t.X, t.Y}
	}
	return ws
}

// noActionFlag distinguishes a silent do-nothing from a hallucinated act narrated
// in prose (the model "says" it moved without emitting a tool call).
func (r *Runner) noActionFlag(text string) string {
	low := strings.ToLower(text)
	for name := range r.specs {
		if strings.Contains(low, name) {
			return "tool_call_in_prose"
		}
	}
	return "no_action"
}

func (r *Runner) recordStart(ctx context.Context) {
	cfg := &resolvedConfig{Seed: r.cfg.Seed, MaxTurns: r.cfg.MaxTurns, ResetEvery: r.cfg.ResetEvery, CogCap: r.cfg.CognitiveCap}
	if p, err := r.be.Props(ctx); err == nil {
		cfg.URL, cfg.NCtx = "", p.NCtx
		cfg.Model = p.ModelAlias
		if cfg.Model == "" {
			cfg.Model = p.ModelID
		}
	}
	r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: 0, Event: "start", T: nowRFC3339(), Config: cfg, World: r.worldState()})
}

func (r *Runner) recordRaw(exchange int, res turn.Result, err error) {
	rr := rawRecord{
		Run: r.cfg.RunID, Turn: r.turn, Exchange: exchange, T: nowRFC3339(),
		Request:  rawRequest{Messages: summarizeMessages(r.conv), Tools: toolNames(r.defs)},
		Response: rawResponse{Content: res.Text, Reasoning: res.Reasoning},
	}
	for _, tc := range res.ToolCalls {
		rr.Response.ToolCalls = append(rr.Response.ToolCalls, rawToolCall{Name: tc.Function.Name, Args: tc.Function.Arguments})
	}
	if err != nil {
		rr.Response.Error = err.Error()
		rr.Flags = append(rr.Flags, "model_error")
	}
	if err == nil && len(res.ToolCalls) == 0 {
		rr.Flags = append(rr.Flags, r.noActionFlag(res.Text))
	}
	r.raw.write(rr)
}

// --- live render (observer) ---

func (r *Runner) printf(format string, a ...any) {
	if !r.cfg.Quiet {
		fmt.Fprintf(r.out, format, a...)
	}
}

func (r *Runner) printTurn(v prompt.View) {
	if r.cfg.Quiet {
		return
	}
	fmt.Fprintf(r.out, "\n── turn %d ──\n%s\n", r.turn, r.w.Render())
}

func (r *Runner) printAct(name string, args json.RawMessage, result, flag string) {
	if r.cfg.Quiet {
		return
	}
	mark := "·"
	if name == "move" {
		mark = "→"
	}
	line := fmt.Sprintf("  %s %s %s", mark, name, strings.TrimSpace(string(args)))
	if flag != "" {
		line += "  [" + flag + "]"
	}
	fmt.Fprintf(r.out, "%s\n    %s\n", line, trim(result, 120))
}

func menuLabels(v prompt.View) []string {
	out := make([]string, 0, len(v.Actions))
	for _, a := range v.Actions {
		out = append(out, a.Label)
	}
	return out
}

func toolNames(defs []backend.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

func trim(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
