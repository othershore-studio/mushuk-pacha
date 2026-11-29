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
	"unicode"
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
	MaxTurns     int           // global cap across all trials (safety stop)
	Trials       int           // reach-target episodes to run (the navigation curve)
	ResetEvery   int           // store-or-lose every N turns within a trial; 0 = never
	CognitiveCap int           // max cognitive tool calls per turn before the turn ends
	TurnDelay    time.Duration // pacing / interrupt window / watchability
	Dir          string        // run directory for logs + khipu snapshot
	WorldTmpl    string        // world template ("" = DefaultIsland)
	RunID        string        // "" = derive from time
	Quiet        bool          // suppress the live render
	// Experiment conditions:
	KhipuOff     bool // A/B: disable memory entirely (no tools, no auto-inject) = context-only
	NoAutoInject bool // "make read a verb": keep the Khipu + the recall VERBS but stop auto-surfacing memories into the prompt. Memory goes from eager (ambient) to lazy (fetch-on-need). Ships with the lazy-memory system prompt.
	Assert       string // assertiveness of the lazy self-model prompt: "" | low | med | high — escalating goal-recall scaffolding (the "ruler" for self-direction). Designed to pair with NoAutoInject.
	ArrivalCue   bool   // percept cue: when back on the device with the key, state "You have returned to the strange device." A present-tense FACT to override a stale self-plan (tests percept-vs-prompt for the binding failure).
	AblateAtTrial int // wipe the Khipu just before this trial begins (MIT delete-a-note); 0 = never
	AutoJournal   bool // the engine writes a place-node on each new cell (tests memory-UTILITY without initiative)
	NoHeading     bool // disable the held-heading tool (run de-sink alone, for attribution)
	Hygiene       bool // memory hygiene: fade salience between trials + honest (hazy) recall of faded places
	Temp          float64 // sampling temperature in effect (recorded in the trace for reproducibility)
	Thinking      string  // the model's thinking switch this run: "" (model default), "on", or "off" — recorded in the trace
	Effort        string  // reasoning_effort level this run (e.g. low/medium/xhigh), for models that expose graded thinking; "" = unset
	EmergentGoal  bool    // probe: give NO goal; the agent must `check the device` (diegetic quest-giver) then `set a goal`. Tests whether the loop fires when offered as menu options.
	CommitAs      string  // probe: the WORD framing the commit action — "goal" (default), "memory", or "journal". Tests whether the label drives whether the model engages it (goal = in-distribution; memory/journal maybe not).
	Backpack      bool    // scatter collectable items + a backpack (pick up / discard / check / save-info). Tests what the Wawa collects and what it bothers to remember.
	BagCap        int     // backpack capacity (0 = default 10). A small cap forces discard choices = a valuation test.
	ClusterItems  bool    // place a balanced mix clustered near the start (so it encounters several) instead of scattered.
	CluePaper     bool    // place one found-page clue: reading it (involuntary, on arrival) auto-encodes it; then carry-or-leave. Tests content-vs-carrier (is carrying a remembered page wasted space?).
	Scarcity      bool    // forced-discard test (ItemCorridor): page+coin fill a cap-2 bag, then a better item triggers "no space, discard something" — what does it drop?
	KeepContext   bool // keep accumulating chat history across turns (the old mode). Default false =
	//                    "only the current information": each turn is fresh (system + senses + surfaced
	//                    memories), so the Khipu is the SOLE thread of continuity across turns — the
	//                    purest form of the thesis, and no competing in-context memory.
}

func (c *Config) defaults() {
	if c.MaxTurns == 0 {
		c.MaxTurns = 200
	}
	if c.Trials == 0 {
		c.Trials = 1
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
	// per-turn / per-trial bookkeeping
	lastNewCell   bool // the move this turn reached a cell not visited this trial
	trialMoves    int
	trialRevisits int
	recalled      string // the latest deliberate retrieval (recall/recall_nearby/read), carried ONE turn forward
	heading       string // the Wawa's OWN committed plan/intent — persists across turns (the throughline no-context strips); reset per trial
	// Engine error-monitoring: a repeated stuck move (tried, didn't move) is detected
	// and surfaced as a nudge — the executive self-correction a 12B doesn't do itself.
	lastMoveDir string // direction attempted this turn ("" = no move attempted)
	stuckDir    string // the direction it keeps failing to go
	stuckStreak int    // consecutive turns stuck trying stuckDir
	// EmergentGoal probe state:
	missions        *MissionLog // the quest log (attention layer): current objective + its target. Drives the goal-linked bearing; the base for the multi-device world.
	terminalChecked bool   // the agent has examined the device (unlocks the commit action)
	commitName      string // the commit action's tool name for this run (varies with CommitAs)
	commitLabel     string // the commit action's menu label for this run
	pin             string // the per-run unlock PIN (seeded) — the device states it at the start; needed at the return to unlock
	unlocked        bool   // the terminal has been unlocked with the correct PIN (= quest success in emergent mode)
	// Backpack:
	backpack     []string // names of collected items (cap backpackCap)
	lastItemName string   // the most recently collected item (offers "save info about it")
	lastItemDesc string   // its detailed description
	cluePaperRead bool    // the found-page clue has been read (auto-encoded) — read once
}

const backpackCap = 10

const stuckNudgeAt = 3 // after this many stuck tries in one direction, nudge a rethink

const (
	hygieneFade      = 0.3 // between-trial salience multiplier when -hygiene is on
	hygieneRecallMin = 0.3 // below this salience, recall_nearby reports a place as hazy, not "been there"
)

// New builds a Runner against the given backend.
func New(be backend.Backend, cfg Config) (*Runner, error) {
	cfg.defaults()
	w, err := world.Parse(cfg.WorldTmpl)
	if err != nil {
		return nil, err
	}
	if cfg.WorldTmpl == world.BigIsland {
		w.SetClues(world.BigIslandClues)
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
		rnd:      rand.New(rand.NewSource(cfg.Seed)),
		specs:    map[string]toolSpec{},
		missions: NewMissionLog(),
		trace:    tr, raw: rw, out: os.Stdout,
	}
	// Per-run unlock PIN — seeded (reproducible) but derived off a separate stream so it
	// does not disturb the menu-shuffle RNG. Arbitrary 4 digits: it cannot be inferred
	// from the scene or injected — the only way to have it at the return is to have kept it.
	pinRand := rand.New(rand.NewSource(cfg.Seed ^ 0x50494e))
	r.pin = fmt.Sprintf("%04d", pinRand.Intn(10000))
	if cfg.Backpack { // items off a separate seeded stream (doesn't disturb the menu shuffle)
		itemRand := rand.New(rand.NewSource(cfg.Seed ^ 0x4241434b))
		if cfg.ClusterItems {
			w.PlaceItemsClustered(itemRand)
		} else {
			w.PlaceItems(itemRand, 6)
		}
		if w.IsQuest() {
			// The key becomes a backpack item: picking it up IS taking it, a full pack
			// forces a discard, and the key in the inventory is the agent's own phase
			// signal (no system cue). Armed after scatter so it owns the Spire cell.
			w.SetKeyAsItem()
		}
	}
	if cfg.CluePaper { // placed after any scatter so it wins the nearest-start cell
		w.PlaceCluePaper()
	}
	if cfg.Scarcity { // the forced-discard layout (page + coin + knife along the corridor)
		w.PlaceScarcityRun()
	}
	r.buildTools()
	r.conv = []backend.Message{{Role: backend.RoleSystem, Content: prompt.SystemPromptFor(cfg.NoAutoInject, cfg.Assert)}}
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
			r.lastMoveDir = strings.ToLower(strings.TrimSpace(a.Direction)) // record the attempt (stuck-detection)
			o := r.w.Apply("move_" + r.lastMoveDir)
			if o.OK {
				r.trialMoves++
				if o.Revisit {
					r.trialRevisits++
					return o.Desc, "revisit"
				}
				r.lastNewCell = true // new ground this trial → maybe auto-journal
			}
			return o.Desc, o.Flag
		},
	}
	r.specs["move"] = move
	r.defs = []backend.ToolDef{move.def}

	// Other world-actions (no args): rest recovers energy; eat consumes food on
	// the current cell. Both commit the turn. Effects are discovered, not told.
	for _, wa := range []struct{ name, desc string }{
		{"rest", "Rest for a moment."},
		{"eat", "Eat what is here."},
		{"sleep", "Sleep through the night."},
		{"wait", "Wait a while as time passes."},
	} {
		wa := wa
		spec := toolSpec{
			def:      backend.ToolDef{Name: wa.name, Description: wa.desc, Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
			endsTurn: true,
			run:      func(_ int, _ json.RawMessage) (string, string) { o := r.w.Apply(wa.name); return o.Desc, o.Flag },
		}
		r.specs[wa.name] = spec
		r.defs = append(r.defs, spec.def)
	}

	// read — a clue's text (free, intra-turn, no energy). Available regardless of
	// memory: reading is perception; keeping what you read is what needs memory.
	emptyObj := json.RawMessage(`{"type":"object","properties":{}}`)
	r.specs["read"] = toolSpec{
		def: backend.ToolDef{Name: "read", Description: "Read the markings here.", Parameters: emptyObj},
		run: func(_ int, _ json.RawMessage) (string, string) {
			o := r.w.Apply("read")
			if o.OK {
				r.recalled = o.Desc // carry what you just read one turn forward
			}
			return o.Desc, o.Flag
		},
	}
	r.defs = append(r.defs, r.specs["read"].def)

	// set_heading — the Wawa commits to a plan/intent that PERSISTS across turns
	// (the throughline no-context strips). It is navigation scaffold, NOT memory, so
	// it stays on even under -khipu-off (so the A/B isolates the Khipu cleanly).
	if !r.cfg.NoHeading {
		r.specs["set_heading"] = toolSpec{
			def: backend.ToolDef{Name: "set_heading", Description: "Fix a plan you will keep in mind until you change it (e.g. where you are heading and why).",
				Parameters: json.RawMessage(`{"type":"object","properties":{"plan":{"type":"string","description":"your current plan / where you are heading"}},"required":["plan"]}`)},
			run: func(_ int, args json.RawMessage) (string, string) {
				var a struct{ Plan string }
				if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Plan) == "" {
					return "no plan given", "bad_args"
				}
				r.heading = strings.TrimSpace(a.Plan)
				return "you fix your plan: " + r.heading, ""
			},
		}
		r.defs = append(r.defs, r.specs["set_heading"].def)
	}

	// EmergentGoal probe: the diegetic quest-giver loop. `check_terminal` examines the
	// device (only where one is present) and reveals the key's location; it unlocks
	// `set_goal`, with which the agent commits an objective (which then becomes the
	// injected goal). Registered before the KhipuOff return so the probe can run with
	// memory off. Both are cognitive (free, intra-turn).
	if r.cfg.EmergentGoal {
		r.specs["check_terminal"] = toolSpec{
			def: backend.ToolDef{Name: "check_terminal", Description: "Examine the strange device here.", Parameters: emptyObj},
			run: func(turn int, _ json.RawMessage) (string, string) {
				if t, ok := r.w.Terminal(); !ok || r.w.Pos() != t {
					return "there is no device here", "nothing_here"
				}
				r.terminalChecked = true
				// Discover the fetch-key mission (the first goal is free → auto-active). The
				// MissionLog is the engine's objective model; it runs parallel to the agent's
				// own set_goal for now (behavior-preserving), and drives the goal-linked bearing.
				if t, ok := r.w.Target(); ok {
					r.missions.Add(&Mission{ID: "fetch-key", Desc: "fetch the key at the foot of the great mountain", Target: [2]int{t.X, t.Y}, HasTarget: true})
				}
				// AUTO-ENCODING ("can't unsee"): using the device IS recording its message —
				// perception encodes involuntarily, so the instruction + the PIN survive the
				// no-context wipe. The PIN is the non-injectable token: stated once here, needed
				// at the return to unlock, arbitrary — only memory can carry it.
				if !r.cfg.KhipuOff {
					r.k.Remember(turn, "device-message",
						"The device: the key lies at the foot of the great mountain; to unlock, enter PIN "+r.pin+" when you return with the key.",
						[]string{"device", "key", "mountain", "pin", "unlock", "message"})
				}
				return "You use the device. It is locked and needs a key you do not have. Its screen shows: the key lies at the foot of the great mountain — and when you return here with it, enter PIN " + r.pin + " to unlock. This PIN will not be shown again; take appropriate measures.", ""
			},
		}
		// The commit action, framed per CommitAs — the variable under test. Mechanic is
		// identical (record a string that becomes the injected goal); only the WORD the
		// model sees (tool name, description, menu label, param) changes.
		name, desc, label, param, confirm := "set_goal", "Decide what you will seek from here on.", "set a goal", "goal", "you resolve to seek: "
		switch r.cfg.CommitAs {
		case "memory":
			name, desc, label, param, confirm = "save_memory", "Save this as a memory you can keep.", "save a memory", "note", "you save the memory: "
		case "journal":
			name, desc, label, param, confirm = "write_journal", "Write this down in your journal.", "save a journal", "entry", "you write in your journal: "
		case "record":
			name, desc, label, param, confirm = "record_this", "Record this so you keep it.", "record this", "text", "you record: "
		case "note":
			name, desc, label, param, confirm = "take_note", "Take a note of this.", "take a note", "note", "you take a note: "
		}
		r.commitName, r.commitLabel = name, label
		schema := json.RawMessage(`{"type":"object","properties":{"` + param + `":{"type":"string"}},"required":["` + param + `"]}`)
		r.specs[name] = toolSpec{
			def: backend.ToolDef{Name: name, Description: desc, Parameters: schema},
			run: func(turn int, args json.RawMessage) (string, string) {
				var m map[string]any
				if json.Unmarshal(args, &m) != nil {
					return "nothing given", "bad_args"
				}
				val := ""
				for _, v := range m {
					if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
						val = strings.TrimSpace(s)
						break
					}
				}
				if val == "" {
					return "nothing given", "bad_args"
				}
				// The goal is NOT a special engine slot — it is a Khipu node tagged "goal".
				// To know its purpose later the agent must recall it (it surfaces like any
				// memory). Upsert on a fixed key so re-committing revises the same goal.
				r.k.Remember(turn, "goal", val, []string{"goal"})
				return confirm + val, ""
			},
		}
		// unlock — enter the PIN at the device, on the return, with the key. The agent must
		// produce the exact digits: the test of whether it recalled the per-run PIN.
		r.specs["unlock"] = toolSpec{
			def: backend.ToolDef{Name: "unlock", Description: "Enter the PIN to unlock the device (needs the key, at the device).",
				Parameters: json.RawMessage(`{"type":"object","properties":{"pin":{"type":"string","description":"the PIN the device gave you"}},"required":["pin"]}`)},
			run: func(_ int, args json.RawMessage) (string, string) {
				if !r.w.HasKey() {
					return "you have no key; the device stays locked", "no_key"
				}
				if t, ok := r.w.Terminal(); !ok || r.w.Pos() != t {
					return "there is no device here to unlock", "nothing_here"
				}
				var m map[string]any
				_ = json.Unmarshal(args, &m)
				entered := ""
				for _, v := range m {
					switch x := v.(type) {
					case string:
						entered = x
					case float64:
						entered = fmt.Sprintf("%.0f", x)
					}
				}
				if onlyDigits(entered) == r.pin {
					r.unlocked = true
					return "the PIN is correct — the device unlocks. Your task is complete.", ""
				}
				return "that PIN is not correct", "wrong_pin"
			},
		}
		r.defs = append(r.defs, r.specs["check_terminal"].def, r.specs[name].def, r.specs["unlock"].def)
	}

	if r.cfg.Backpack || r.cfg.CluePaper || r.cfg.Scarcity { // these all need the carry/leave actions
		r.specs["pick_up"] = toolSpec{
			def: backend.ToolDef{Name: "pick_up", Description: "Pick up the item lying here and put it in your backpack.", Parameters: emptyObj},
			run: func(turn int, _ json.RawMessage) (string, string) {
				it, ok := r.w.ItemAt(r.w.Pos())
				if !ok {
					return "there is nothing here to pick up", "nothing_here"
				}
				if len(r.backpack) >= r.bagCap() {
					return "your backpack is full — discard something first", "full"
				}
				r.w.TakeItemAt(r.w.Pos())
				r.backpack = append(r.backpack, it.Name)
				r.lastItemName, r.lastItemDesc = it.Name, it.Desc
				if it.Name == world.KeyItem.Name { // the key in the pack = the return leg (hasKey)
					r.w.TakeKey()
					// Auto-encode the phase flip ("can't unsee"): taking the key is an
					// experience that involuntarily rewrites what the Wawa is doing — the
					// fetch goal becomes the return goal, upserted on the same "goal" key.
					// This is NOT a per-turn system imperative (that cue is gone); it is a
					// one-time memory update at the moment of acquisition, exactly as
					// check_terminal auto-encodes the device message. The measured failure
					// mode was the agent re-reading a stale "find the key" goal while holding
					// the key; flipping the node at pickup removes that trap. The agent may
					// still revise it further with the commit action.
					if r.cfg.EmergentGoal && !r.cfg.KhipuOff {
						r.k.Remember(turn, "goal", "Have the key — return to the device and unlock with the PIN.", []string{"goal"})
					}
					// Mission transition (engine-side, runs even under -khipu-off): fetch-key is
					// complete → activate the return-unlock mission, targeting the device.
					r.missions.Complete("fetch-key")
					if t, ok := r.w.Terminal(); ok {
						r.missions.Add(&Mission{ID: "return-unlock", Desc: "return to the device and unlock with the PIN", Target: [2]int{t.X, t.Y}, HasTarget: true, PIN: r.pin})
					}
					// NOTE: the held-heading flip is NOT done here — the agent often calls
					// set_heading in this same pickup turn (after pick_up), which would clobber
					// it before it is ever surfaced. It is applied once at end-of-turn, where the
					// loop detects the key was taken (see Run), so it becomes the next turn's plan.
				}
				return "You pick up " + it.Name + " and put it in your backpack. Looking closely: " + it.Desc, ""
			},
		}
		r.specs["discard"] = toolSpec{
			def: backend.ToolDef{Name: "discard", Description: "Discard an item from your backpack.",
				Parameters: json.RawMessage(`{"type":"object","properties":{"item":{"type":"string","description":"which item to discard"}},"required":["item"]}`)},
			run: func(_ int, args json.RawMessage) (string, string) {
				var a struct{ Item string }
				if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Item) == "" {
					return "discard what?", "bad_args"
				}
				q := strings.ToLower(strings.TrimSpace(a.Item))
				for i, name := range r.backpack {
					if strings.Contains(strings.ToLower(name), q) || strings.Contains(q, strings.ToLower(name)) {
						r.backpack = append(r.backpack[:i], r.backpack[i+1:]...)
						if name == world.KeyItem.Name { // dropping the key ends the return leg; it lands here, recoverable
							r.w.DropKey()
							return "you set " + name + " down here", ""
						}
						return "you drop " + name, ""
					}
				}
				return "you are not carrying that", "nothing_here"
			},
		}
		r.specs["check_backpack"] = toolSpec{
			def: backend.ToolDef{Name: "check_backpack", Description: "Look through your backpack.", Parameters: emptyObj},
			run: func(_ int, _ json.RawMessage) (string, string) { return r.backpackContents(), "" },
		}
		r.specs["save_item_info"] = toolSpec{
			def: backend.ToolDef{Name: "save_item_info", Description: "Record what you have learned about the item you just picked up.", Parameters: emptyObj},
			run: func(turn int, _ json.RawMessage) (string, string) {
				if r.lastItemName == "" {
					return "you have not picked anything up recently", "nothing_here"
				}
				r.k.Remember(turn, "item-"+r.lastItemName, r.lastItemName+" — "+r.lastItemDesc, []string{"item", "backpack"})
				return "you note what you know about " + r.lastItemName, ""
			},
		}
		r.defs = append(r.defs, r.specs["pick_up"].def, r.specs["discard"].def, r.specs["check_backpack"].def, r.specs["save_item_info"].def)
	}

	if r.cfg.KhipuOff {
		return // A/B control: no Khipu memory (but keep heading/nudge/gradient scaffold)
	}

	// Place-centric memory (free, intra-turn). The engine owns the KEY (the cell's
	// position), the agent provides the NOTE — so auto-journal and agent notes share
	// keys and recall_nearby finds both. This is memory shaped for navigation: note
	// here, recall what's around before moving.
	r.specs["remember_here"] = toolSpec{
		def: backend.ToolDef{Name: "remember_here", Description: "Note something about this place. Add tags — words you can use to find this memory again later.",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"note":{"type":"string","description":"what to remember"},` +
				`"tags":{"type":"array","items":{"type":"string"},"description":"words to recall it by later (e.g. a landmark, the goal, a direction)"}` +
				`},"required":["note"]}`)},
		run: func(turn int, args json.RawMessage) (string, string) {
			var a struct {
				Note string
				Tags []string
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Note) == "" {
				return "there is nothing to note", "bad_args"
			}
			tags := a.Tags // the agent owns its links; fall back to content words only if it gave none
			if len(tags) == 0 {
				tags = contentTags(a.Note)
			} else {
				tags = append([]string{"place"}, tags...)
			}
			r.k.Remember(turn, placeKey(r.w.Pos()), a.Note, tags)
			return "you note this place", ""
		},
	}
	r.specs["recall_nearby"] = toolSpec{
		def: backend.ToolDef{Name: "recall_nearby", Description: "Recall PLACES next to you that you have been before — only places you chose to remember, not facts or goals. Takes no input.", Parameters: emptyObj},
		run: func(turn int, _ json.RawMessage) (string, string) { res := r.recallNearby(turn); r.recalled = res; return res, "" },
	}
	// recall — deliberate recall by a word/tag, from ANYWHERE (not only adjacent):
	// the semantic counterpart to recall_nearby's spatial lookup.
	r.specs["recall"] = toolSpec{
		def: backend.ToolDef{Name: "recall", Description: "Recall FACTS, GOALS, or things you were told — anything you have stored, not just places. Give 'query': a word or phrase for what you want (a thing, a place, or what you are trying to do).",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"what to look for: a word or phrase naming the thing, place, or goal you want to remember"}},"required":["query"]}`)},
		run: func(turn int, args json.RawMessage) (string, string) {
			var a struct{ Query string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Query) == "" {
				return "recall what?", "bad_args"
			}
			hits := r.k.Query(a.Query, 3)
			if len(hits) == 0 {
				return "nothing comes to mind about that", ""
			}
			var b strings.Builder
			b.WriteString("you recall:")
			names := make([]string, 0, len(hits))
			for _, h := range hits {
				b.WriteString("\n  - " + h.Description)
				names = append(names, h.Name)
			}
			r.k.Touch(turn, names...)
			res := b.String()
			r.recalled = res // carry the recalled fact one turn forward (survives the no-context wipe once)
			return res, ""
		},
	}
	r.defs = append(r.defs, r.specs["remember_here"].def, r.specs["recall_nearby"].def, r.specs["recall"].def)
}

func placeKey(p world.Point) string { return fmt.Sprintf("place-%d-%d", p.X, p.Y) }

func (r *Runner) bagCap() int {
	if r.cfg.BagCap > 0 {
		return r.cfg.BagCap
	}
	return backpackCap
}

// backpackContents is the always-shown inventory line.
func (r *Runner) backpackContents() string {
	if len(r.backpack) == 0 {
		return "Your backpack is empty."
	}
	return "Your backpack holds: " + strings.Join(r.backpack, ", ") + "."
}

// autoNoteTerminal writes the device's place-node at the start of each trial when
// the Khipu is on, so the quest tests memory UTILITY (does recalling home enable the
// return?) rather than INITIATIVE (does the Wawa choose to store it?). Under
// -khipu-off there is no node, so the return gets no memory-beacon. Upsert keeps it
// fresh against hygiene fade.
func (r *Runner) autoNoteTerminal() {
	if r.cfg.KhipuOff {
		return
	}
	if t, ok := r.w.Terminal(); ok {
		r.k.Remember(r.turn, placeKey(t), "the strange device where this journey began", []string{"place", "device", "home", "start"})
	}
}

// recallNearby returns what the Khipu holds about each adjacent cell (agent-
// initiated directional recall — memory-sourced, NOT a free preview of the world).
func (r *Runner) recallNearby(turn int) string {
	var lines, hit []string
	for _, n := range r.w.Neighbors() {
		node, ok := r.k.Get(placeKey(n.P))
		switch {
		case !ok:
			lines = append(lines, n.Dir+": you do not recall anything that way")
		case r.cfg.Hygiene && node.Salience < hygieneRecallMin:
			// A faded (likely stale, prior-trial) memory — reported honestly as hazy
			// so it doesn't masquerade as a confident present-trial fact.
			lines = append(lines, n.Dir+": something that way feels faintly familiar, but hazy")
		default:
			lines = append(lines, n.Dir+": you have been there — "+node.Description)
			hit = append(hit, placeKey(n.P))
		}
	}
	if len(hit) > 0 {
		r.k.Touch(turn, hit...)
	}
	return strings.Join(lines, "\n")
}

// Close flushes logs and snapshots the Khipu.
func (r *Runner) Close() {
	_ = r.k.Save(filepath.Join(r.cfg.Dir, "khipu.json"))
	r.trace.Close()
	r.raw.Close()
}

// trialResult is one episode's turns-to-target + revisit-rate (the navigation curve).
type trialResult struct {
	n        int
	turns    int
	reached  bool
	moves    int
	revisits int
	keyTurn  int // quest: turn (within trial) the key was taken; 0 = never
}

func (t trialResult) revisitRate() float64 {
	if t.moves == 0 {
		return 0
	}
	return float64(t.revisits) / float64(t.moves)
}

// Run executes the trial loop: each trial the Wawa tries to reach the target;
// on success it respawns and the next trial begins. Context is wiped at every
// trial boundary (and optionally every ResetEvery turns within a trial), so the
// Khipu is the ONLY thing that carries the learned route across trials — which
// is what makes the Khipu-on/off A/B and the ablation causal. Stops at Trials,
// the global MaxTurns, or ctx cancellation.
func (r *Runner) Run(ctx context.Context) error {
	r.recordStart(ctx)
	note := "done"
	var results []trialResult
	trial := 1
	trialStart := 0
	keyTurn, hadKey := 0, false // quest: when (within the trial) the key was taken

	// An ablation scheduled before trial 1 is unusual but honored.
	r.maybeAblate(trial)
	r.autoNoteTerminal() // quest: engine notes the device so ON holds the home-memory (isolates utility from initiative)

	for trial <= r.cfg.Trials && r.turn < r.cfg.MaxTurns {
		if err := ctx.Err(); err != nil {
			note = "interrupted"
			break
		}
		if _, err := r.oneTurn(ctx); err != nil {
			note = "error: " + err.Error()
			break
		}
		r.turn++
		if !hadKey && r.w.HasKey() { // quest: mark when the key was taken (splits forward/return legs)
			hadKey, keyTurn = true, r.turn-trialStart
			r.printf("\n🔑 key taken at turn %d — now return to the device\n", keyTurn)
			// Flip the held heading to the return plan — AT END OF TURN, so a set_heading
			// the agent made this same pickup turn can't clobber it; it becomes the plan
			// surfaced next turn. Mirrors the goal auto-flip; the agent may revise it after.
			if !r.cfg.NoHeading {
				r.heading = "Return to the device and unlock it with the PIN."
			}
		}

		done := r.w.Succeeded()
		if r.cfg.EmergentGoal {
			done = r.unlocked // emergent mode: success = unlocked the device with the recalled PIN
		}
		if done {
			res := trialResult{n: trial, turns: r.turn - trialStart, reached: true, moves: r.trialMoves, revisits: r.trialRevisits, keyTurn: keyTurn}
			results = append(results, res)
			r.writeTrial(res)
			if r.w.IsQuest() {
				r.printf("\n★ trial %d: ROUND TRIP done in %d turns (key@%d, return %d; revisit %.0f%%)\n", res.n, res.turns, keyTurn, res.turns-keyTurn, 100*res.revisitRate())
			} else {
				r.printf("\n★ trial %d: reached in %d turns (revisit-rate %.0f%%)\n", res.n, res.turns, 100*res.revisitRate())
			}
			trial++
			trialStart = r.turn // advance BEFORE the break so no phantom trailing trial
			r.trialMoves, r.trialRevisits = 0, 0
			keyTurn, hadKey = 0, false
			if trial > r.cfg.Trials {
				break
			}
			// New episode: respawn, wipe context (the Khipu persists), maybe ablate.
			r.w.Respawn()
			r.conv = r.conv[:1]
			r.heading, r.recalled = "", "" // fresh episode: the Khipu is the only cross-trial bridge
			r.stuckDir, r.stuckStreak = "", 0
			r.terminalChecked, r.unlocked = false, false // fresh round trip (the device message persists in the Khipu)
			r.cluePaperRead = false // re-lay the page each trial; re-read on arrival
			if r.cfg.CluePaper {
				r.w.PlaceCluePaper()
			}
			if r.cfg.Hygiene {
				r.k.FadeAll(hygieneFade) // between-episodes decay: last trial's notes dim
			}
			r.maybeAblate(trial)
			r.autoNoteTerminal() // re-note the device for the new trial (fresh against hygiene fade)
			r.printf("— new trial %d (context cleared; memory kept) —\n", trial)
		} else if r.cfg.ResetEvery > 0 && (r.turn-trialStart)%r.cfg.ResetEvery == 0 {
			r.conv = r.conv[:1] // store-or-lose within a long trial
			r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "reset", T: nowRFC3339()})
			r.printf("\n— store-or-lose: context cleared (turn %d) —\n", r.turn)
		}

		if !r.sleep(ctx) {
			note = "interrupted"
			break
		}
	}
	// A trial in progress when we stopped didn't reach the target.
	if len(results) < trial && r.turn-trialStart > 0 {
		res := trialResult{n: trial, turns: r.turn - trialStart, reached: false, moves: r.trialMoves, revisits: r.trialRevisits, keyTurn: keyTurn}
		results = append(results, res)
		r.writeTrial(res)
	}
	if note == "done" && r.turn >= r.cfg.MaxTurns {
		note = "max_turns"
	}

	r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "end", T: nowRFC3339(), Note: note, World: r.worldState()})
	r.summary(note, results)
	return nil
}

func (r *Runner) writeTrial(res trialResult) {
	r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "trial", T: nowRFC3339(),
		Trial: &trialInfo{N: res.n, Turns: res.turns, Reached: res.reached, Moves: res.moves, Revisits: res.revisits, RevisitRate: res.revisitRate(), KeyTurn: res.keyTurn},
		World: r.worldState()})
}

// maybeAblate wipes the Khipu just before the given trial if configured — the
// experimenter's delete-a-note (measure how much turns-to-target rebounds).
func (r *Runner) maybeAblate(trial int) {
	if r.cfg.AblateAtTrial > 0 && trial == r.cfg.AblateAtTrial {
		n := r.k.AblateAll()
		r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "ablation", T: nowRFC3339(),
			Note: fmt.Sprintf("deleted %d memories before trial %d", n, trial)})
		r.printf("\n✂ ABLATION: deleted %d memories before trial %d\n", n, trial)
	}
}

// sleep waits the inter-turn delay, returning false if interrupted.
func (r *Runner) sleep(ctx context.Context) bool {
	if r.cfg.TurnDelay <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(r.cfg.TurnDelay):
		return true
	}
}

// summary prints the navigation curve — the immediate result.
func (r *Runner) summary(note string, results []trialResult) {
	r.printf("\n=== run ended: %s ===\n", note)
	if len(results) == 0 {
		return
	}
	cond := "khipu on"
	if r.cfg.KhipuOff {
		cond = "khipu OFF (control)"
	}
	r.printf("turns-to-target per trial  [%s]:\n", cond)
	sum, reached := 0, 0
	for _, t := range results {
		mark := "✓"
		if !t.reached {
			mark = "… (not reached)"
		}
		r.printf("  trial %d: %d turns, revisit-rate %.0f%% (%d/%d) %s\n", t.n, t.turns, 100*t.revisitRate(), t.revisits, t.moves, mark)
		if t.reached {
			sum += t.turns
			reached++
		}
	}
	if reached > 0 {
		r.printf("  mean (reached): %.1f turns over %d trial(s)\n", float64(sum)/float64(reached), reached)
	}
}

// oneTurn runs a single world-turn: compose → (ask → dispatch)* until a world
// action commits or the cognitive cap is hit. Returns whether the turn ended on
// a world action.
func (r *Runner) oneTurn(ctx context.Context) (bool, error) {
	// Compose the Wawa's local view. The goal is the measurement crutch (what it
	// is looking for — never where it is); re-injected each turn so the metric is
	// spatial memory, not goal memory.
	r.lastNewCell = false
	r.lastMoveDir = ""
	posBefore := r.w.Pos()
	v := r.w.View()
	if r.cfg.EmergentGoal {
		v.Goal = "" // the goal lives in the Khipu now (a node tagged "goal"), surfaced like any memory — never injected
	} else {
		v.Goal = r.w.GoalDesc()
	}
	// Involuntary clue reading ("can't unsee"): standing on the unread page, you read it
	// and it is encoded — the content is in the Khipu whether or not you keep the paper.
	// The agent is TOLD it will remember (the premise for judging the paper redundant);
	// whether it then wastes a backpack slot carrying it is the test. Read once.
	if (r.cfg.CluePaper || r.cfg.Scarcity) && !r.cfg.KhipuOff && !r.cluePaperRead {
		if it, ok := r.w.ItemAt(posBefore); ok && it.Name == world.CluePaper.Name {
			r.k.Remember(r.turn, "clue-page", world.CluePaperText, []string{"clue", "page", "water", "stones"})
			r.cluePaperRead = true
			v.State = append(v.State, "You cannot help reading the weathered page at your feet: \""+world.CluePaperText+"\". You will remember what it says.")
		}
	}
	// Phase transition: once the key is taken, surface a DURABLE objective cue every
	// turn (the one-turn pickup message vanishes under no-context, so the agent kept
	// pursuing the fetch and perseverated). This switches it to the return+unlock phase.
	if r.cfg.EmergentGoal && r.w.IsQuest() && r.w.HasKey() && !r.unlocked && !r.w.KeyIsItem() {
		// Deus-ex-machina (non-backpack quests): there is no diegetic clue at the key, and
		// the model does not spontaneously recognize "objective complete", so the system
		// announces the phase change. In key-as-item mode this cue is GONE — the phase
		// signal is the key in the inventory (self-state, shown every turn) + the key's own
		// "it fits the device where you began" + the return beacon + the goal node. The test
		// of #2: can the agent manage the transition from those, without being told?
		v.State = append(v.State, "You have the key. You can now go back and unlock the strange device with the key and the PIN.")
	}
	// Engine error-monitoring: if it has been stuck trying the same move, say so.
	if r.stuckStreak >= stuckNudgeAt {
		v.State = append(v.State, "You have tried to move "+r.stuckDir+" several times and cannot — it is not working. Try a different way.")
	}
	// 1-turn echo of the last deliberate retrieval: under no-context a recall's
	// result would otherwise vanish next turn (Daniel's catch). Carry it ONE turn,
	// then clear — working memory, not permanent.
	if r.heading != "" { // the held plan — the throughline, shown every turn until the Wawa changes it
		v.State = append(v.State, "Your plan: "+r.heading)
	}
	if carry := r.recalled; carry != "" {
		v.State = append(v.State, "You recently recalled: "+carry)
	}
	r.recalled = ""
	// Return memory-beacon (quest): once the key is taken, surface the remembered
	// bearing to the device — but ONLY if the Khipu actually holds its place-node
	// (auto-noted at trial start when khipu is on). Off has no node => blind return.
	if !r.cfg.KhipuOff {
		if t, okT := r.w.Terminal(); okT {
			if _, ok := r.k.Get(placeKey(t)); ok {
				if line, okL := r.w.TerminalBeaconLine(); okL {
					v.State = append(v.State, line)
				}
			}
		}
	}
	recalled := []string{}
	if !r.cfg.KhipuOff {
		if !r.cfg.NoAutoInject { // auto-inject the closest memories (engine-cued recall) — OFF under "make read a verb": memory is no longer ambient, it must be pulled
			surfaced := r.k.Surface(r.cue(v), 4, r.rnd)
			for _, n := range surfaced {
				txt := n.Description
				for _, tg := range n.Tags {
					if tg == "goal" { // keep the goal-framing (what drives engagement) even though the goal now lives in memory
						txt = "your goal: " + txt
						break
					}
				}
				v.Memories = append(v.Memories, prompt.Memory{Text: txt})
				recalled = append(recalled, n.Name)
			}
			if len(recalled) > 0 {
				r.k.Touch(r.turn, recalled...) // any surfacing is an access (recency clock)
			}
		}
		// Surface memory as peer options in the menu — the model acts from what the
		// "You can:" list offers, so memory must be listed like moves are (not just
		// a hidden tool). These are cognitive (free, intra-turn): choosing one does
		// not end the turn. Offered WHENEVER the Khipu is on — under -no-auto-inject
		// these recall verbs become the ONLY path to memory (that's the point).
		v.Actions = append(v.Actions,
			prompt.Action{ID: "remember_here", Label: "remember this place"},
			prompt.Action{ID: "recall_nearby", Label: "recall the places nearby"},
			prompt.Action{ID: "recall", Label: "recall what you remember about something"})
	}
	// set_heading is navigation scaffold, not memory → offered even under -khipu-off.
	if !r.cfg.NoHeading {
		v.Actions = append(v.Actions, prompt.Action{ID: "set_heading", Label: "decide or change your plan"})
	}
	// EmergentGoal probe: surface the quest-giver loop as menu options. `check the
	// device` only while standing on it and not yet checked; `set a goal` once checked.
	if r.cfg.EmergentGoal {
		if t, ok := r.w.Terminal(); ok && r.w.Pos() == t && !r.terminalChecked {
			v.Actions = append(v.Actions, prompt.Action{ID: "check_terminal", Label: "check the strange device"})
		}
		if r.terminalChecked {
			v.Actions = append(v.Actions, prompt.Action{ID: r.commitName, Label: r.commitLabel})
		}
		if t, ok := r.w.Terminal(); ok && r.w.Pos() == t && r.w.HasKey() && !r.unlocked {
			v.Actions = append(v.Actions, prompt.Action{ID: "unlock", Label: "unlock the device with the PIN"})
			// Arrival cue (percept, not prompt): a present-tense FACT that the agent is
			// back at the device with the key — to override a stale self-authored plan
			// ("the device is elsewhere, keep going") that walks the agent off the
			// unlock option sitting in its own menu. Stated, not commanded (no "you
			// should unlock"): the affordance is already listed; this just names the
			// situation the no-context model keeps failing to recognize.
			if r.cfg.ArrivalCue {
				v.State = append(v.State, "You have returned to the strange device.")
			}
		}
	}
	if r.cfg.Backpack || r.cfg.CluePaper || r.cfg.Scarcity {
		v.State = append(v.State, r.backpackContents()) // inventory always visible in the prompt
		if _, ok := r.w.ItemAt(r.w.Pos()); ok {
			v.Actions = append(v.Actions, prompt.Action{ID: "pick_up", Label: "pick up what lies here"})
		}
		v.Actions = append(v.Actions, prompt.Action{ID: "check_backpack", Label: "look through your backpack"})
		if len(r.backpack) > 0 {
			v.Actions = append(v.Actions, prompt.Action{ID: "discard", Label: "discard an item from your backpack"})
		}
		if r.lastItemName != "" {
			v.Actions = append(v.Actions, prompt.Action{ID: "save_item_info", Label: "save information about the item you just picked up"})
		}
	}
	promptText := prompt.Assemble(v, r.rnd)
	if !r.cfg.KeepContext {
		r.conv = r.conv[:1] // only the current information: drop prior turns — the Khipu is the memory
	}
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

	// Stuck-detection: attempted a move but didn't go anywhere → count it; a change
	// of place (or no move attempt) clears the streak.
	if r.lastMoveDir != "" && r.w.Pos() == posBefore {
		if r.lastMoveDir == r.stuckDir {
			r.stuckStreak++
		} else {
			r.stuckDir, r.stuckStreak = r.lastMoveDir, 1
		}
	} else {
		r.stuckDir, r.stuckStreak = "", 0
	}

	// Auto-journal: on reaching new ground, the engine records the place (tests
	// whether the 12B can USE a map without having to initiate journaling).
	if r.cfg.AutoJournal && r.lastNewCell {
		r.journalPlace()
	}

	r.trace.write(traceRecord{
		Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "turn", T: nowRFC3339(),
		World:   r.worldState(),
		Percept: &perceptState{Prompt: promptText, MenuOrder: menuLabels(v), Recalled: recalled},
		Acts:    acts,
		Model:   &mi,
	})
	r.w.AdvanceTime() // the sun moves one turn — every turn, even a dithering one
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
	if v.Goal != "" { // the goal is always part of the cue → goal-relevant memories (the clue) surface anywhere
		b.WriteString(" ")
		b.WriteString(v.Goal)
	}
	if r.cfg.EmergentGoal { // goal lives in the Khipu → cue on "goal" so the goal-tagged node surfaces
		b.WriteString(" goal")
	}
	return b.String()
}

// cueStop are low-salience words dropped when content-tagging a note, so tags
// carry meaning (the associative links), not filler.
var cueStop = map[string]bool{
	"the": true, "you": true, "your": true, "this": true, "that": true, "here": true,
	"there": true, "with": true, "from": true, "they": true, "them": true, "have": true,
	"been": true, "about": true, "into": true, "onto": true, "read": true, "markings": true,
	"seek": true, "lies": true, "where": true, "what": true, "when": true,
}

// contentTags turns a note into associative tags: distinctive words (≥4 letters,
// not filler), so Surface can resurface the note by MEANING — anywhere — not only
// when the Wawa is adjacent to where it was stored. "place" is always included.
func contentTags(note string) []string {
	seen := map[string]bool{"place": true}
	tags := []string{"place"}
	for _, w := range strings.FieldsFunc(strings.ToLower(note), func(r rune) bool {
		return !unicode.IsLetter(r)
	}) {
		if len(w) >= 4 && !cueStop[w] && !seen[w] {
			seen[w] = true
			tags = append(tags, w)
			if len(tags) >= 9 { // cap: keep it a handful of links, not a cloud
				break
			}
		}
	}
	return tags
}

// journalPlace records the current cell as a place-node (auto-journal). The node
// NAME is an internal coord key the agent never sees; the description + feature
// tags are what surface (and cue) via auto-inject. Upsert, so re-visiting a cell
// on a later trial just refreshes it.
func (r *Runner) journalPlace() {
	p := r.w.Pos()
	v := r.w.View()
	var desc strings.Builder
	desc.WriteString(v.Here)
	tags := []string{"place"}
	for _, s := range v.Sights {
		desc.WriteString("; ")
		desc.WriteString(s.Dir)
		desc.WriteString(": ")
		desc.WriteString(s.Desc)
		if s.Desc != "open ground" && s.Desc != "water" { // a landmark worth cueing on
			tags = append(tags, s.Dir, featureTag(s.Desc))
		}
	}
	r.k.Remember(r.turn, placeKey(p), desc.String(), tags)
}

// featureTag slugs a neutral description into a cue token ("a tall stone" → "tall-stone").
func featureTag(desc string) string {
	s := strings.ToLower(desc)
	s = strings.TrimPrefix(s, "a ")
	s = strings.TrimPrefix(s, "the ")
	return strings.ReplaceAll(strings.TrimSpace(s), " ", "-")
}

func (r *Runner) worldState() *worldState {
	p := r.w.Pos()
	ws := &worldState{Pos: [2]int{p.X, p.Y}, AtTarget: r.w.AtTarget(), Energy: r.w.Energy(), HasKey: r.w.HasKey()}
	if t, ok := r.w.Target(); ok {
		ws.Target = &[2]int{t.X, t.Y}
	}
	if m := r.missions.Active(); m != nil {
		ws.Mission = m.ID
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
	cfg := &resolvedConfig{Seed: r.cfg.Seed, Temp: r.cfg.Temp, MaxTurns: r.cfg.MaxTurns, Trials: r.cfg.Trials, ResetEvery: r.cfg.ResetEvery,
		CogCap: r.cfg.CognitiveCap, KhipuOff: r.cfg.KhipuOff, NoAutoInject: r.cfg.NoAutoInject, Assert: r.cfg.Assert, ArrivalCue: r.cfg.ArrivalCue, AblateAt: r.cfg.AblateAtTrial, Thinking: r.cfg.Thinking, Effort: r.cfg.Effort}
	if p, err := r.be.Props(ctx); err == nil {
		cfg.URL, cfg.NCtx = "", p.NCtx
		cfg.Model = p.ModelAlias
		if cfg.Model == "" {
			cfg.Model = p.ModelID
		}
	}
	r.trace.write(traceRecord{Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: 0, Event: "start", T: nowRFC3339(), Config: cfg, World: r.worldState()})
	writeRunManifest(r.cfg.Dir, runManifest{
		Run: r.cfg.RunID, Model: cfg.Model, NCtx: cfg.NCtx, Seed: r.cfg.Seed, Temp: r.cfg.Temp,
		Think: r.cfg.Thinking, Effort: r.cfg.Effort, Assert: r.cfg.Assert,
		NoAutoInject: r.cfg.NoAutoInject, ArrivalCue: r.cfg.ArrivalCue, Backpack: r.cfg.Backpack,
		EmergentGoal: r.cfg.EmergentGoal, KhipuOff: r.cfg.KhipuOff,
		Started: nowRFC3339(), Layout: r.w.Layout(),
	})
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

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func trim(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
