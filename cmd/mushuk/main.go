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
	noHeading := fs.Bool("no-heading", false, "disable the held-heading tool (run de-sink alone)")
	freeRoam := fs.Bool("free-roam", false, "no goal/target and no success: the world is just there, run to the turn cap — tests whether a goalless Wawa generates any behavior (spirit as the only latent driver). Use with a non-quest world.")
	mirror := fs.Bool("mirror", false, "place a findable mirror: standing on it offers the self-portrait act (describe yourself). The self-description phase.")
	stateLink := fs.Bool("state-link", false, "state the full instrumental chain (photo/hum → spirit → energy) at ALL spirit levels, not just the low-spirit nudge — tests whether naming the LINK produces proactive spirit management.")
	hardCooldown := fs.Bool("hard-cooldown", false, "HARD-enforce the expressive cooldown: an on-cooldown activity is refused (no lift) even if called off-menu — forces variety. Default off (soft). Toggle for models that fixate on one activity.")
	recentLog := fs.Bool("recent-log", false, "show a 'Recently you: …' log of the last few actions in the percept — the fresh-each-turn model otherwise can't know it's repeating. Tests whether awareness changes the choice toward variety.")
	keepContext := fs.Bool("keep-context", false, "keep chat history across turns (old mode); default: each turn is fresh, Khipu is the only memory")
	ablateAt := fs.Int("ablate-at", 0, "wipe the Khipu just before this trial (MIT delete-a-note); 0 = never")
	quiet := fs.Bool("quiet", false, "suppress the live render")
	temp := fs.Float64("temp", 0.3, "sampling temperature — the Wawa's 'character' (low = stable). Swept to study temp↔stability")
	think := fs.String("think", "default", "model thinking switch via the chat template (enable_thinking): 'default' (model/server default), 'on', or 'off'")
	effort := fs.String("effort", "", "reasoning_effort level for models that expose graded thinking (e.g. low|medium|xhigh); '' = unset. Check a model's /props chat_template_caps for its accepted levels")
	minP := fs.Float64("min-p", 0, "min_p sampling (0 = omit)")
	backpack := fs.Bool("backpack", false, "scatter collectable items + a backpack (pick up / discard / check / save-info); tests what the Wawa collects and remembers")
	bagCap := fs.Int("bag-cap", 0, "backpack capacity (0 = 10); a small cap forces discard choices = a valuation test")
	cluePaper := fs.Bool("clue-paper", false, "place one found-page clue near the start: reading it (involuntary, on arrival) auto-encodes it; then carry-or-leave (tests content-vs-carrier)")
	scarcity := fs.Bool("scarcity", false, "forced-discard test: ItemCorridor with page+coin filling a cap-2 bag, then a better item triggers 'no space, discard' — what does it drop? (forces -world itemcorridor)")
	mapFlag := fs.Bool("map", false, "give the Wawa a look_at_map tool: an on-demand COMPLETE map (terrain + its position @ + goal X). Stage 1 of the map-vs-compass test.")
	mapOnly := fs.Bool("map-only", false, "map-only navigation: suppress the objective's directional bearing (the compass) so the Wawa must navigate from the map alone (implies -map).")
	detour := fs.Bool("detour", false, "append detour guidance to the system prompt (the shortest path may be blocked; you may need to move away from the goal temporarily) — A/B for the objective-greedy failure")
	diag := fs.Bool("diag", false, "wide perception: 8-way (diagonal) local senses + a hint on crossing cells (ground that spans water) — gives the local info to execute a detour")
	crossObj := fs.Bool("crossobj", false, "objective-swap arm: on reaching the river, push a 'cross the river' objective (bearing to the crossing) ahead of the original and queue it — harness the objective-greedy drive toward the crossing")
	crossBlind := fs.Bool("cross-blind", false, "FoW variant of -crossobj: the 'cross the river' objective carries NO bearing — the Wawa must discover the crossing from local perception (pair with -diag)")
	fowMap := fs.Bool("fow-map", false, "fog-of-war explored map: look_at_map shows only cells seen so far (accumulating/persisting) — spatial memory; destination bearing kept")
	homeBeacon := fs.Bool("home-beacon", false, "make the terminal a far-visible beacon (a home-pull on the return leg) — disambiguates blind-return failure: beacon asymmetry vs recall-invocation gap")
	emptyBeacons := fs.Bool("empty-beacons", false, "on reaching a beacon landmark (tree/mountain/stone), the percept says there is nothing of interest there — deflate the salience that fixates the Wawa")
	headingCue := fs.Bool("heading-cue", false, "percept states 'You are heading X' (momentum cue) — helps the fresh-each-turn Wawa keep a direction instead of re-approaching a deflated beacon")
	crossEager := fs.Bool("cross-eager", false, "refine -crossobj: on the RETURN leg only (key in hand), inject 'cross back' the moment the key is taken so it leads straight to the crossing; forward leg stays dynamic (eager-at-start fixates the Wawa on the home/device cell). Implies -crossobj")
	domBearing := fs.Bool("dom-bearing", false, "dominant-axis bearing: the objective arrow says 'to the west, and a little north' when one axis leads (>=3x), so the Wawa spends the long leg first instead of the corner-stranding zigzag")
	diagMove := fs.Bool("diag-move", false, "real 8-way MOVEMENT (diagonal steps), not just -diag perception; destination-passable still enforced so the single crossing stays the only way over the water — removes the cardinal zigzag")
	chainOff := fs.Bool("chain-off", false, "suppress the 1-turn recall carry: a recalled memory is NOT re-surfaced next turn (vanishes under no-context unless re-recalled) — the chain-off arm of the memory-exploitation re-test (does cross-turn persistence of recall results drive exploitation?)")
	anthropicModel := fs.String("anthropic", "", "use the Claude backend instead of the local llama-server, with this model (e.g. claude-haiku-5-5, claude-sonnet-5-5, claude-opus-5-5); reads ANTHROPIC_API_KEY. A non-local path for cross-model experiments; temp/seed/effort do not apply (adaptive thinking).")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	tmpl := world.BigIsland
	switch *worldName {
	case "island":
		tmpl = world.DefaultIsland
	case "quest":
		tmpl = world.QuestIsland
	case "bigquest":
		tmpl = world.BigQuestIsland
	case "rift":
		tmpl = world.RiftQuest
	case "riftflip":
		tmpl = world.RiftQuestFlipY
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

	// Backend selection. Default = the local llama-server (sovereign path). -anthropic
	// <model> opts into the Claude backend for cross-model experiments (ANTHROPIC_API_KEY),
	// a deliberate non-local path. The -temp/-seed/-think/-effort knobs are llama.cpp-specific
	// (applied to the concrete LlamaCppNative); Claude runs adaptive thinking and rejects
	// temperature, so those knobs don't apply there and are recorded as such in the trace.
	var be backend.Backend
	var url string
	t := *temp
	ms := int(*seed)
	thinkMode := ""
	effortRec := *effort
	if *anthropicModel != "" {
		be, url = taita.Anthropic(*anthropicModel)
		t, thinkMode, effortRec = 0, "adaptive", "" // n/a for Claude; recorded for reproducibility
		fmt.Printf("→ %s  (adaptive thinking; temp/seed/effort not applicable)\n", url)
	} else {
		var lc *backend.LlamaCppNative
		lc, url = taita.FromEnv()
		// Fix the model's sampling for reproducibility: a (temp, seed) pair fully
		// determines a run. Seed = the master -seed (drives our RNG too). min_p omitted
		// when 0 so the model/server default stands.
		var mp *float64
		if *minP > 0 {
			mp = minP
		}
		lc.SetSampling(&t, mp)
		lc.SetSeed(&ms)
		// Thinking switch (enable_thinking): "default" leaves the model/server default; the
		// server applies each model's own template, so this is interpreted per-model.
		switch *think {
		case "on", "true", "1":
			b := true
			lc.SetThinking(&b)
			thinkMode = "on"
		case "off", "false", "0":
			b := false
			lc.SetThinking(&b)
			thinkMode = "off"
		}
		if *effort != "" {
			lc.SetEffort(*effort)
		}
		effortLabel := *effort
		if effortLabel == "" {
			effortLabel = "unset"
		}
		fmt.Printf("→ %s  (temp %.2f, seed %d, think %s, effort %s)\n", url, t, ms, map[bool]string{true: thinkMode, false: "default"}[thinkMode != ""], effortLabel)
		be = lc
	}
	if _, err := be.Props(ctx); err != nil {
		return fmt.Errorf("cannot reach the model at %s: %w", url, err)
	}

	r, err := run.New(be, run.Config{
		Seed: *seed, MaxTurns: *turns, Trials: *trials, ResetEvery: *reset, CognitiveCap: *cap_,
		TurnDelay: *delay, Dir: *dir, WorldTmpl: tmpl, Quiet: *quiet,
		KhipuOff: *khipuOff, AblateAtTrial: *ablateAt, KeepContext: *keepContext,
		NoHeading: *noHeading, FreeRoam: *freeRoam, Mirror: *mirror, StateLink: *stateLink, HardCooldown: *hardCooldown, RecentLog: *recentLog, Temp: t, Thinking: thinkMode, Effort: effortRec,
		Backpack: *backpack, BagCap: *bagCap, CluePaper: *cluePaper, Scarcity: *scarcity,
		Map: *mapFlag || *mapOnly, MapOnly: *mapOnly, Detour: *detour, Diag: *diag, CrossObj: *crossObj || *crossBlind || *crossEager, CrossBlind: *crossBlind, CrossEager: *crossEager, DomBearing: *domBearing, DiagMove: *diagMove, ChainOff: *chainOff, FowMap: *fowMap, HomeBeacon: *homeBeacon, EmptyBeacons: *emptyBeacons, HeadingCue: *headingCue,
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
