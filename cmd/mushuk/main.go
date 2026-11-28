// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command mushuk is the Mushuk Pacha runner. Phase 0 proves the pipe to the
// model: `hello` streams a plain reply; `toolcheck` de-risks the riskiest
// dependency — does the small model, via Taita + --jinja, emit a parseable
// tool call? The world engine and the Khipu memory come in later phases.
//
// Connection comes from the environment:
//
//	MUSHUK_URL    inference endpoint (default http://localhost:8080; set to e.g. http://yuki:8788)
//	MUSHUK_TOKEN  bearer token, if the gateway is auth-fronted (optional)
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/othershore-studio/mushuk-pacha/internal/backend"
	"github.com/othershore-studio/mushuk-pacha/internal/run"
	"github.com/othershore-studio/mushuk-pacha/internal/taita"
	"github.com/othershore-studio/mushuk-pacha/internal/turn"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "hello":
		err = cmdHello()
	case "toolcheck":
		err = cmdToolcheck()
	case "run":
		err = cmdRun(os.Args[2:])
	case "view":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: mushuk view <rundir>")
			os.Exit(2)
		}
		err = cmdView(os.Args[2])
	case "watch":
		err = cmdWatch(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "mushuk: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "mushuk: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `mushuk — Mushuk Pacha runner (Phase 0)

usage:
  mushuk hello       prove the pipe: stream a one-line reply from the model
  mushuk toolcheck   de-risk: confirm the model returns a parseable tool_call
  mushuk run [flags] run the world loop (the Wawa explores); 'run -h' for flags
  mushuk view <dir>  render a run directory (trace/raw/khipu) as a readable digest
  mushuk watch <dir> Inti — follow a run live (god's-eye map, thought, memory); replays finished runs too

environment:
  MUSHUK_URL    inference endpoint (default http://localhost:8080)
  MUSHUK_TOKEN  bearer token, if the gateway is auth-fronted (optional)
`)
}

// connect builds the backend and reports the connected model, failing loudly if
// the endpoint is unreachable (a dead backend is an error, never a silent pass).
func connect(ctx context.Context) (backend.Backend, error) {
	be, url := taita.FromEnv()
	fmt.Printf("→ %s\n", url)
	props, err := be.Props(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the model at %s (set MUSHUK_URL): %w", url, err)
	}
	name := props.ModelAlias
	if name == "" {
		name = props.ModelID
	}
	fmt.Printf("  model: %s  (n_ctx %d)\n\n", name, props.NCtx)
	return be, nil
}

func cmdHello() error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	be, err := connect(ctx)
	if err != nil {
		return err
	}
	msgs := []backend.Message{
		{Role: backend.RoleUser, Content: "Say hello in one short, friendly sentence."},
	}
	r, err := turn.Ask(ctx, be, msgs, nil, func(tok string) { fmt.Print(tok) })
	if err != nil {
		return err
	}
	fmt.Println()
	reportUsage(r)
	return nil
}

func cmdToolcheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	be, err := connect(ctx)
	if err != nil {
		return err
	}

	// One dummy tool with a tiny schema. We ask the model to use it; the point is
	// purely whether a parseable tool_call comes back.
	params := json.RawMessage(`{
		"type": "object",
		"properties": {
			"mood": {"type": "string", "description": "one word for how you feel right now"}
		},
		"required": ["mood"]
	}`)
	tools := []backend.ToolDef{{
		Name:        "report_status",
		Description: "Report your current mood. Call this instead of answering in prose.",
		Parameters:  params,
	}}
	msgs := []backend.Message{
		{Role: backend.RoleSystem, Content: "You are a helpful agent with tools. When asked how you feel, you MUST call the report_status tool rather than replying in text."},
		{Role: backend.RoleUser, Content: "How are you feeling right now?"},
	}

	r, err := turn.Ask(ctx, be, msgs, tools, nil)
	if err != nil {
		return err
	}
	reportUsage(r)

	if len(r.ToolCalls) == 0 {
		if r.Text != "" {
			fmt.Printf("\nmodel replied in prose instead of calling the tool:\n  %s\n", r.Text)
		}
		return fmt.Errorf("FAIL: no tool_call returned — the model (or its llama.cpp parser) did not emit one. " +
			"Next lever: GBNF/grammar-constrained decoding (add a grammar field to backend.ChatRequest)")
	}

	fmt.Printf("\n✅ PASS: %d tool call(s) returned\n", len(r.ToolCalls))
	for i, tc := range r.ToolCalls {
		fmt.Printf("  [%d] %s(%s)", i, tc.Function.Name, tc.Function.Arguments)
		// Confirm the arguments are valid JSON — a half-parsed call is a soft fail.
		if tc.Function.Arguments != "" {
			var v any
			if jerr := json.Unmarshal([]byte(tc.Function.Arguments), &v); jerr != nil {
				fmt.Printf("  ⚠ arguments are not valid JSON: %v", jerr)
			}
		}
		fmt.Println()
	}
	return nil
}

func cmdRun(argv []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	seed := fs.Int64("seed", 1, "RNG seed (reproducible runs)")
	turns := fs.Int("turns", 200, "global max turns (safety stop across all trials)")
	trials := fs.Int("trials", 1, "reach-target episodes to run (the navigation curve)")
	reset := fs.Int("reset", 0, "store-or-lose within a trial: clear context every N turns (0 = only at trial boundaries)")
	cap_ := fs.Int("cap", 6, "max cognitive tool calls per turn before the turn ends")
	delay := fs.Duration("delay", 2*time.Second, "pause between turns (pacing / interrupt window)")
	dir := fs.String("dir", "", "run directory for logs (default runs/<id>)")
	worldName := fs.String("world", "big", "world: 'big' (beacons, reach the stone), 'quest' (there-and-back: fetch the key, return to the device), or 'island' (tiny)")
	khipuOff := fs.Bool("khipu-off", false, "A/B control: disable memory entirely (context-only)")
	noAutoInject := fs.Bool("no-auto-inject", false, "make read a verb: keep the Khipu + recall tools but stop auto-surfacing memory (lazy/fetch-on-need); ships the matching self-model prompt")
	assert := fs.String("assert", "", "assertiveness of the lazy self-model prompt: low|med|high (escalating goal-recall scaffolding). Designed to pair with -no-auto-inject")
	arrivalCue := fs.Bool("arrival-cue", false, "percept cue: state 'You have returned to the strange device.' when back on it with the key (a present-tense fact to override a stale self-plan)")
	autoJournal := fs.Bool("auto-journal", false, "engine writes a place-node on each new cell (tests memory USE without initiative)")
	noHeading := fs.Bool("no-heading", false, "disable the held-heading tool (run de-sink alone)")
	hygiene := fs.Bool("hygiene", false, "memory hygiene: fade salience between trials + honest (hazy) recall of faded places")
	keepContext := fs.Bool("keep-context", false, "keep chat history across turns (old mode); default: each turn is fresh, Khipu is the only memory")
	ablateAt := fs.Int("ablate-at", 0, "wipe the Khipu just before this trial (MIT delete-a-note); 0 = never")
	quiet := fs.Bool("quiet", false, "suppress the live render")
	temp := fs.Float64("temp", 0.3, "sampling temperature — the Wawa's 'character' (low = stable). Swept to study temp↔stability")
	think := fs.String("think", "default", "model thinking switch via the chat template (enable_thinking): 'default' (model/server default), 'on', or 'off'")
	effort := fs.String("effort", "", "reasoning_effort level for models that expose graded thinking (e.g. low|medium|xhigh); '' = unset. Check a model's /props chat_template_caps for its accepted levels")
	minP := fs.Float64("min-p", 0, "min_p sampling (0 = omit)")
	emergentGoal := fs.Bool("emergent-goal", false, "probe: give no goal; the agent must 'check the device' then commit (tests whether the diegetic loop fires)")
	commitAs := fs.String("commit-as", "goal", "emergent-goal probe: frame the commit action as 'goal' (default), 'memory', or 'journal' — tests whether the label drives engagement")
	backpack := fs.Bool("backpack", false, "scatter collectable items + a backpack (pick up / discard / check / save-info); tests what the Wawa collects and remembers")
	bagCap := fs.Int("bag-cap", 0, "backpack capacity (0 = 10); a small cap forces discard choices = a valuation test")
	clusterItems := fs.Bool("cluster-items", false, "place a balanced mix clustered near the start (encounters several) instead of scattered")
	cluePaper := fs.Bool("clue-paper", false, "place one found-page clue near the start: reading it (involuntary, on arrival) auto-encodes it; then carry-or-leave (tests content-vs-carrier)")
	scarcity := fs.Bool("scarcity", false, "forced-discard test: ItemCorridor with page+coin filling a cap-2 bag, then a better item triggers 'no space, discard' — what does it drop? (forces -world itemcorridor)")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	tmpl := world.BigIsland
	switch *worldName {
	case "island":
		tmpl = world.DefaultIsland
	case "quest":
		tmpl = world.QuestIsland
	case "tinyquest":
		tmpl = world.TinyQuest
	case "smallquest":
		tmpl = world.SmallQuest
	}
	if *scarcity { // the forced-discard test owns its layout
		tmpl = world.ItemCorridor
	}

	// Ctrl-C ends the run gracefully (snapshots the Khipu, writes the end event).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	be, url := taita.FromEnv()
	// Fix the model's sampling for reproducibility: a (temp, seed) pair fully
	// determines a run. Seed = the master -seed (drives our RNG too). min_p omitted
	// when 0 so the model/server default stands.
	t := *temp
	var mp *float64
	if *minP > 0 {
		mp = minP
	}
	be.SetSampling(&t, mp)
	ms := int(*seed)
	be.SetSeed(&ms)
	// Thinking switch (enable_thinking): "default" leaves the model/server default; the
	// server applies each model's own template, so this is interpreted per-model.
	thinkMode := ""
	switch *think {
	case "on", "true", "1":
		b := true
		be.SetThinking(&b)
		thinkMode = "on"
	case "off", "false", "0":
		b := false
		be.SetThinking(&b)
		thinkMode = "off"
	}
	if *effort != "" {
		be.SetEffort(*effort)
	}
	effortLabel := *effort
	if effortLabel == "" {
		effortLabel = "unset"
	}
	switch *assert {
	case "", "low", "med", "high":
	default:
		return fmt.Errorf("-assert must be low, med, or high (got %q)", *assert)
	}
	if *assert != "" && !*noAutoInject {
		fmt.Fprintln(os.Stderr, "mushuk: note: -assert is designed to pair with -no-auto-inject (the assertive prompt tells the model to recall what auto-inject would otherwise push)")
	}
	assertLabel := *assert
	if assertLabel == "" {
		assertLabel = "off"
	}
	fmt.Printf("→ %s  (temp %.2f, seed %d, think %s, effort %s, assert %s)\n", url, t, ms, map[bool]string{true: thinkMode, false: "default"}[thinkMode != ""], effortLabel, assertLabel)
	if _, err := be.Props(ctx); err != nil {
		return fmt.Errorf("cannot reach the model at %s (set MUSHUK_URL): %w", url, err)
	}

	r, err := run.New(be, run.Config{
		Seed: *seed, MaxTurns: *turns, Trials: *trials, ResetEvery: *reset, CognitiveCap: *cap_,
		TurnDelay: *delay, Dir: *dir, WorldTmpl: tmpl, Quiet: *quiet,
		KhipuOff: *khipuOff, NoAutoInject: *noAutoInject, Assert: *assert, ArrivalCue: *arrivalCue, AblateAtTrial: *ablateAt, AutoJournal: *autoJournal, KeepContext: *keepContext,
		NoHeading: *noHeading, Hygiene: *hygiene, Temp: t, Thinking: thinkMode, Effort: *effort, EmergentGoal: *emergentGoal, CommitAs: *commitAs,
		Backpack: *backpack, BagCap: *bagCap, ClusterItems: *clusterItems, CluePaper: *cluePaper, Scarcity: *scarcity,
	})
	if err != nil {
		return err
	}
	defer r.Close()
	return r.Run(ctx)
}

func reportUsage(r turn.Result) {
	if r.Usage != nil {
		fmt.Printf("  [%d prompt + %d completion = %d tokens", r.Usage.PromptTokens, r.Usage.CompletionTokens, r.Usage.TotalTokens)
		if r.Timings != nil && r.Timings.PredictPerSecond > 0 {
			fmt.Printf(", %.1f tok/s", r.Timings.PredictPerSecond)
		}
		fmt.Println("]")
	}
}
