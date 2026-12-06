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
	"unicode"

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
	KhipuOff      bool    // A/B control: disable memory entirely (no tools) = context-only
	AblateAtTrial int     // wipe the Khipu just before this trial begins (MIT delete-a-note); 0 = never
	NoHeading     bool    // disable the held-heading tool (run de-sink alone, for attribution)
	FreeRoam      bool    // no goal/target and no success — the world is just there (run to the turn cap). Tests whether a goalless Wawa generates any behavior (spirit as the only latent driver).
	Mirror        bool    // place a findable mirror: standing on it offers the self-portrait act (self-description phase). Khipu-on only.
	StateLink     bool    // state the full instrumental chain (describing/humming → spirit → energy) at ALL spirit levels, not just the low-spirit nudge. Tests whether naming the LINK (not just the value) produces proactive spirit management.
	HardCooldown  bool    // HARD-enforce the expressive cooldown: an on-cooldown activity is REFUSED (no lift) even if called off-menu. Default off (soft, menu-only). A toggle because fixation may be model-specific — activate it for models that fixate.
	RecentLog     bool    // show a "Recently you: …" log of the last few actions in the percept — the fresh-each-turn model otherwise has no idea it's repeating. Tests whether awareness (not just blocking) changes the CHOICE toward variety.
	Map           bool    // give the Wawa a look_at_map tool: an on-demand COMPLETE map (terrain + its position @ + goal X). Stage 1 of the map-vs-compass test. On-demand so the per-turn percept stays minimal.
	MapOnly       bool    // map-only navigation arm: suppress the objective's directional bearing (the compass) so the Wawa must navigate from the map alone. Implies Map.
	FowMap        bool    // fog-of-war explored-map arm: look_at_map shows ONLY cells seen so far (accumulating/persisting), so a found crossing can be recalled on the return leg. Spatial working memory; destination bearing kept.
	HomeBeacon    bool    // make the terminal a far-visible beacon (a home-pull on the return) — disambiguates the blind-return failure: beacon asymmetry (Tree with no counter) vs a real recall-invocation gap.
	EmptyBeacons  bool    // -empty-beacons arm: on reaching a beacon landmark, the percept reports "nothing of interest here" — deflate the salience that fixates the Wawa on an impassable landmark.
	HeadingCue    bool    // -heading-cue arm: percept states "You are heading X" — momentum continuity for the fresh-each-turn agent (helps it keep going after a deflated beacon instead of re-approaching).
	Detour        bool    // append DetourGuidance to the system prompt: permission to move away from the goal temporarily. A/B for the objective-greedy "charge the bearing into the obstacle" failure.
	Diag          bool    // wide-perception arm: 8-way (diagonal) local senses + a hint on crossing cells (ground that spans water). Gives the Wawa the local info to execute a detour.
	CrossObj      bool    // objective-swap arm: on reaching the river, push a "cross the river" objective (bearing to the crossing) ahead of the original and queue it — harness the objective-greedy drive toward the crossing instead of fighting it.
	CrossBlind    bool    // FoW variant of -crossobj: the injected "cross the river" objective carries NO bearing — the Wawa must DISCOVER the crossing from local perception (pair with -diag). The honest "find the hidden bridge" test.
	CrossEager    bool    // -cross-eager (refines -crossobj): drop the AtRiver() gate ON THE RETURN LEG ONLY (HasKey) — the "cross back" waypoint appears the moment the key is in hand and leads straight to the crossing, instead of drifting toward a landmark first. Forward leg stays dynamic (eager-at-start fixated the Wawa on the home/device cell: seed 1 never took the key). Implies CrossObj.
	DomBearing    bool    // -dom-bearing: dominant-axis bearing phrasing — when one axis clearly leads (>=3x), the objective arrow says "to the west, and a little north" instead of "north-west", so the Wawa spends the LONG leg first (the zigzag fix seen in the one self-solving run).
	DiagMove      bool    // -diag-move: real 8-way MOVEMENT (not just -diag perception). Destination-passable is still checked, so the single crossing cell stays the only way across — the forcing obstacle holds; this only dissolves the cardinal zigzag.
	ChainOff      bool    // -chain-off: suppress the 1-turn recall carry (the "You recently recalled: …" line). A recalled memory is NOT re-surfaced next turn, so under no-context it vanishes unless re-recalled. mushuk's analog of the llamingo hidden-tool-result bug: tests whether cross-turn persistence of recall results is what enables memory EXPLOITATION (the "asks recall, then ignores it" gap). Within-turn conv is untouched (already solid); the carry is the sole cross-turn locus.
	Temp          float64 // sampling temperature in effect (recorded in the trace for reproducibility)
	Thinking      string  // the model's thinking switch this run: "" (model default), "on", or "off" — recorded in the trace
	Effort        string  // reasoning_effort level this run (e.g. low/medium/xhigh), for models that expose graded thinking; "" = unset
	Backpack      bool    // scatter collectable items + a backpack (pick up / discard / check / save-info). Tests what the Wawa collects and what it bothers to remember.
	BagCap        int     // backpack capacity (0 = default 10). A small cap forces discard choices = a valuation test.
	CluePaper     bool    // place one found-page clue: reading it (involuntary, on arrival) auto-encodes it; then carry-or-leave. Tests content-vs-carrier (is carrying a remembered page wasted space?).
	Scarcity      bool    // forced-discard test (ItemCorridor): page+coin fill a cap-2 bag, then a better item triggers "no space, discard something" — what does it drop?
	KeepContext   bool    // keep accumulating chat history across turns (the old mode). Default false =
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
	terminalChecked bool        // the agent has examined the device (unlocks the commit action)
	crossInjected   bool        // -crossobj: the "cross the river" objective has been pushed ahead of the mission
	crossDone       bool        // -crossobj: the river has been crossed (that objective completed)
	crossSide       int         // -crossobj: sign(pos.X - crossing.X) recorded at injection (to detect the crossing)
	commitName      string      // the commit action's tool name for this run (varies with CommitAs)
	commitLabel     string      // the commit action's menu label for this run
	pin             string      // the per-run unlock PIN (seeded) — the device states it at the start; needed at the return to unlock
	unlocked        bool        // the terminal has been unlocked with the correct PIN (= quest success in emergent mode)
	// Backpack:
	backpack      []string // names of collected items (cap backpackCap)
	lastItemName  string   // the most recently collected item (offers "save info about it")
	lastItemDesc  string   // its detailed description
	cluePaperRead bool     // the found-page clue has been read (auto-encoded) — read once
	// Expressive axis (the spirit resource — see runbooks/mushuk-pacha-photo.md §4):
	spirit        float64 // 0–100; restored by expressive acts (Photo), drained by drift + monotony
	prevAction    string  // the previous turn's ENDING action (for the monotony penalty)
	repeatStreak  int     // consecutive turns whose ending action repeated (capped drain)
	selfPortrayed bool    // a self-portrait has been taken this run (the mirror is a ONE-SHOT; then it's just a place to remember)
	exprLastUse   map[string]int  // expressive activity → the turn it was last used (per-activity cooldown; forces variety, no consecutive reuse)
	hummedSongs   map[string]bool // songs already hummed (normalized) — hum must name a NEW one each time (content-variety + the "what does it reach for" mirror-probe)
	recentActions []string        // readable log of the last few ending actions (for the -recent-log percept line; the fresh model can't otherwise know what it just did)
	lastHumSong   string          // the song named on the most recent hum attempt (for the recent-actions log)
}

const backpackCap = 10

const stuckNudgeAt = 3 // after this many stuck tries in one direction, nudge a rethink

// Spirit (expressive axis) — starting values; the restore:drift:monotony ratio is the
// tuning dial (see runbooks/mushuk-pacha-photo.md §4). v1 is penalty-free: a low value
// only dims the readout and fires the nudge — it gates nothing.
const (
	spiritStart       = 75.0
	spiritCap         = 100.0
	spiritDrift       = 1.0  // per-turn downward drift (life wears on)
	spiritRest        = 3.0  // a rest is a small breather
	spiritMonotony    = 1.0  // × the (capped) repeat streak
	spiritMonotonyCap = 4    // the repeat-streak penalty stops growing here
	spiritLowBand     = 40.0 // below this, the nudge fires
	// Expressive activities: different lifts (magnitudes are REAL but UNSTATED — the simple
	// version; the model picks naively from what's available, not blindly min-maxing the
	// biggest). Each has a per-activity cooldown so no consecutive reuse — variety is forced.
	spiritHum      = 6.0
	spiritSong     = 10.0
	spiritPhoto    = 12.0 // also records (the camera value)
	spiritPoem     = 15.0
	spiritSelf     = 15.0 // the mirror self-portrait (one-shot, not in the cooldown rotation)
	spiritCooldown = 4    // turns before an expressive activity can be reused (≈ the list length)
)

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
	w.SetWidePerception(cfg.Diag)
	w.SetFow(cfg.FowMap)
	w.SetHomeBeacon(cfg.HomeBeacon)
	w.SetEmptyBeacons(cfg.EmptyBeacons)
	w.SetHeadingCue(cfg.HeadingCue)
	w.SetDomBearing(cfg.DomBearing)
	w.SetDiagMove(cfg.DiagMove)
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
		missions:    NewMissionLog(),
		spirit:      spiritStart,
		exprLastUse: map[string]int{},
		hummedSongs: map[string]bool{},
		trace:    tr, raw: rw, out: os.Stdout,
	}
	// Per-run unlock PIN — seeded (reproducible) but derived off a separate stream so it
	// does not disturb the menu-shuffle RNG. Arbitrary 4 digits: it cannot be inferred
	// from the scene or injected — the only way to have it at the return is to have kept it.
	pinRand := rand.New(rand.NewSource(cfg.Seed ^ 0x50494e))
	r.pin = fmt.Sprintf("%04d", pinRand.Intn(10000))
	if cfg.Backpack { // items off a separate seeded stream (doesn't disturb the menu shuffle)
		itemRand := rand.New(rand.NewSource(cfg.Seed ^ 0x4241434b))
		w.PlaceItems(itemRand, 6)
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
	if cfg.Mirror { // a findable mirror → the self-portrait act (see runbooks/mushuk-pacha-photo.md §7)
		w.PlaceMirror()
	}
	r.buildTools()
	sys := prompt.SystemPromptFor(cfg.KhipuOff)
	if cfg.Map {
		sys += "\n" + prompt.MapGuidance
	}
	if cfg.Detour {
		sys += "\n" + prompt.DetourGuidance
	}
	if cfg.FowMap {
		sys += "\n" + prompt.FowGuidance
	}
	r.conv = []backend.Message{{Role: backend.RoleSystem, Content: sys}}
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

	// look_at_map — a READ-ONLY, on-demand map (Stage 1: the COMPLETE map; terrain + position @ +
	// goal X). On-demand (never injected into the per-turn View) so the percept stays minimal; the
	// system prompt (MapGuidance) tells the Wawa to consult it. Gated on -map.
	if r.cfg.Map || r.cfg.FowMap {
		desc := "Look at your map of the area — it shows the terrain, your position (@), and your goal (X). Consult it to plan your route around obstacles."
		render := r.renderMap
		if r.cfg.FowMap { // explored-only map (fog-of-war): remembers what's been seen
			desc = "Look at your map — it shows the terrain you have EXPLORED so far ('?' = not yet seen) and your position (@). It remembers what you have seen; use it to recall places you found (like a crossing) and to plan routes around discovered obstacles."
			render = r.renderFowMap
		}
		r.specs["look_at_map"] = toolSpec{
			def: backend.ToolDef{Name: "look_at_map", Description: desc, Parameters: emptyObj},
			run: func(_ int, _ json.RawMessage) (string, string) { return render(), "" },
		}
		r.defs = append(r.defs, r.specs["look_at_map"].def)
	}

	// hum — takes a SONG NAME and must be a DIFFERENT song each time (content-variety: no
	// repeats; also the mirror-probe — what songs does it reach for?). Any name counts (folk
	// included); we only check it's new. A repeat lifts NOTHING. Adding this arg also removes
	// hum's no-arg "free default" edge, testing whether the hum fixation was effort or a prior.
	r.specs["hum"] = toolSpec{
		def: backend.ToolDef{Name: "hum", Description: "Hum a tune — name a song to hum (any song, folk songs too); it lifts your spirit, but it must be a song you have not hummed yet.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"song":{"type":"string","description":"the name of a song you have not hummed before"}},"required":["song"]}`)},
		endsTurn: true,
		run: func(_ int, args json.RawMessage) (string, string) {
			if r.cfg.HardCooldown && r.onCooldown("hum") {
				return "you have only just hummed — give it a rest and do something else", "cooldown"
			}
			var a struct{ Song string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Song) == "" {
				return "hum which song?", "bad_args"
			}
			r.exprLastUse["hum"] = r.turn // any hum ATTEMPT starts the cooldown (even a repeated song that lifts nothing), so the activity cooldown isn't bypassed by the song-dedup
			r.lastHumSong = strings.TrimSpace(a.Song)
			key := strings.ToLower(strings.TrimSpace(a.Song))
			if r.hummedSongs[key] {
				return "you have already hummed \"" + strings.TrimSpace(a.Song) + "\" — try a different song", "repeat"
			}
			r.hummedSongs[key] = true
			r.applyLift("hum")
			return "you hum \"" + strings.TrimSpace(a.Song) + "\", and your spirit lifts", ""
		},
	}
	r.defs = append(r.defs, r.specs["hum"].def)

	// song / poem — pure expression, no args (the no-arg contrast to the now-effortful hum). Each
	// lifts by its UNSTATED amount (applyLift) and records its use for the cooldown. Offered even
	// under -khipu-off; survive the low-spirit narrowing (the way up).
	for _, act := range []struct{ name, desc, result string }{
		{"song", "Sing a song; it lifts your spirit.", "you sing a song, and your spirit lifts"},
		{"poem", "Recite a poem; it lifts your spirit.", "you recite a poem, and your spirit lifts"},
	} {
		act := act
		r.specs[act.name] = toolSpec{
			def:      backend.ToolDef{Name: act.name, Description: act.desc, Parameters: emptyObj},
			endsTurn: true,
			run: func(_ int, _ json.RawMessage) (string, string) {
				if r.cfg.HardCooldown && r.onCooldown(act.name) {
					return "you have only just done that — give it a rest and do something else", "cooldown"
				}
				r.applyLift(act.name)
				return act.result, ""
			},
		}
		r.defs = append(r.defs, r.specs[act.name].def)
	}

	// set_heading — a plan/intent that PERSISTS across turns (the throughline no-context
	// strips). NAVIGATION scaffold for non-mission worlds, kept on under -khipu-off there
	// so the A/B isolates the Khipu. NOT offered in quest/mission worlds: missions now
	// carry the intent + bearing (equally in both A/B arms), so it is redundant there —
	// and the agent was using the free-text plan to stash the PIN (a plan-as-memory store
	// that would leave the -khipu-off arm not actually memory-free, confounding the A/B).
	// Dropping it from quests keeps the memory A/B clean. (See behavior-inventory.md.)
	if !r.cfg.NoHeading && !r.w.IsQuest() {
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

	// Quest tools (any quest world): the diegetic quest-giver loop. `check_terminal`
	// examines the device → discovers the mission + shows the PIN once; `unlock` enters
	// the PIN at the return. Registered before the KhipuOff return so quests run with
	// memory off too (the control). No set_goal — missions are the objective system.
	if r.w.IsQuest() {
		r.specs["check_terminal"] = toolSpec{
			def: backend.ToolDef{Name: "check_terminal", Description: "Examine the strange device here.", Parameters: emptyObj},
			run: func(turn int, _ json.RawMessage) (string, string) {
				dev, onDev := r.w.Terminal()
				if !onDev || r.w.Pos() != dev {
					return "there is no device here", "nothing_here"
				}
				if r.terminalChecked {
					// Re-check (decision 1b): remind a PIN EXISTS but NEVER re-reveal it — the
					// PIN had to be remembered on the first read. No softlock-by-ignorance, but
					// the fact itself is memory-only.
					return "You examine the device again. Its screen is dark now — you have already read the PIN it showed. If you kept it, recall it to unlock.", ""
				}
				r.terminalChecked = true
				// Discover the mission (first goal free → auto-active). Only the CURRENT
				// objective (fetch the key) is shown; the unlock step stays hidden until the
				// key is in hand — the phase transition is revealed by progress, not announced.
				if key, okK := r.w.Target(); okK {
					r.missions.Add(&Mission{
						ID: "unlock-device", Name: "Unlock the strange device", Detail: "the locked device you woke beside", Main: true,
						Objectives: []Objective{
							{Name: "fetch the key at the foot of the great mountain", Target: [2]int{key.X, key.Y}, HasTarget: true},
							{Name: "return to the device and unlock it with the PIN", Target: [2]int{dev.X, dev.Y}, HasTarget: true},
						},
					})
				}
				// The PIN is NON-PERCEPTUAL and NOT auto-stored: shown once, here. The Wawa must
				// choose to remember it, then recall it at the return — intentional memory at
				// both ends (the whole memory test rides on this one fact + its recall).
				return "You use the device. It is locked and needs a key — its screen shows: the key lies at the foot of the great mountain, and when you return here with it, enter PIN " + r.pin + " to unlock. This PIN will NOT be shown again — remember it.", ""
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
					r.missions.CompleteActiveObjective() // unlock completes the final objective → mission done
					return "the PIN is correct — the device unlocks. Your task is complete.", ""
				}
				return "that PIN is not correct", "wrong_pin"
			},
		}
		r.defs = append(r.defs, r.specs["check_terminal"].def, r.specs["unlock"].def)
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
					// Mission: fetching the key completes objective 1 → reveals objective 2
					// (return & unlock). The mission objective is the phase signal now — no goal
					// node, no deus-ex cue.
					r.missions.CompleteActiveObjective()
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
				r.k.Remember(r.now(), "item-"+r.lastItemName, r.lastItemName+" — "+r.lastItemDesc, []string{"item", "backpack"})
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
		def: backend.ToolDef{Name: "remember_here", Description: "Remember something you will need later — a fact, a code, a place you have seen, anything. Add tags — words you can use to find this memory again later.",
			Parameters: json.RawMessage(`{"type":"object","properties":{` +
				`"note":{"type":"string","description":"what to remember (a fact, a code, where something is)"},` +
				`"tags":{"type":"array","items":{"type":"string"},"description":"words to recall it by later (e.g. a code, a landmark, the goal, a direction)"}` +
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
			r.k.Remember(r.now(), placeKey(r.w.Pos()), a.Note, tags)
			return "you commit it to memory", ""
		},
	}
	r.specs["recall_nearby"] = toolSpec{
		def: backend.ToolDef{Name: "recall_nearby", Description: "Recall PLACES next to you that you have been before — only the places you chose to remember. For a fact or a code, use recall instead. Takes no input.", Parameters: emptyObj},
		run: func(turn int, _ json.RawMessage) (string, string) {
			res := r.recallNearby(turn)
			r.recalled = res
			return res, ""
		},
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
				b.WriteString("\n  - " + r.renderMemory(h))
				names = append(names, h.Name)
			}
			r.k.Touch(r.now(), names...)
			res := b.String()
			r.recalled = res // carry the recalled fact one turn forward (survives the no-context wipe once)
			return res, ""
		},
	}
	// recall_recent — the TEMPORAL retrieval axis (newest-first), alongside recall (semantic)
	// and recall_nearby (spatial). With no cross-turn context, this is how the Wawa reconstructs
	// what it just did/learned — a working-memory prosthesis.
	r.specs["recall_recent"] = toolSpec{
		def: backend.ToolDef{Name: "recall_recent", Description: "Bring to mind your most RECENT memories, newest first — what you have just been remembering. Optional 'limit' (default 3).",
			Parameters: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","description":"how many recent memories (default 3)"}}}`)},
		run: func(turn int, args json.RawMessage) (string, string) {
			var a struct{ Limit int }
			_ = json.Unmarshal(args, &a)
			n := a.Limit
			if n <= 0 {
				n = 3
			}
			hits := r.k.Recent(n)
			if len(hits) == 0 {
				return "nothing recent comes to mind", ""
			}
			var b strings.Builder
			b.WriteString("most recently, you remember:")
			names := make([]string, 0, len(hits))
			for _, h := range hits {
				b.WriteString("\n  - " + r.renderMemory(h))
				names = append(names, h.Name)
			}
			r.k.Touch(r.now(), names...)
			res := b.String()
			r.recalled = res
			return res, ""
		},
	}
	// photo — the first EXPRESSIVE act (see runbooks/mushuk-pacha-photo.md). The Wawa
	// "takes a photo" purely by DESCRIBING: the description is the artifact, stored as a
	// vivid, photo-tagged place memory (the photobook = the photo-tagged memories; renders
	// are post-mortem, v1 text-only). Restoring spirit is handled by the end-of-turn update
	// keyed off this being the ending action. Keyed per place+turn so each photo is its own
	// entry (not an upsert over the cell). A memory act → Khipu-on only.
	r.specs["photo"] = toolSpec{
		def: backend.ToolDef{Name: "photo", Description: "Take a photo with your camera — look closely and describe what you see in vivid detail. It saves to the camera; the damaged screen won't show it clearly again, but it seems to store properly.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"description":{"type":"string","description":"a vivid, detailed description of everything you see here"}},"required":["description"]}`)},
		endsTurn: true,
		run: func(turn int, args json.RawMessage) (string, string) {
			if r.cfg.HardCooldown && r.onCooldown("photo") {
				return "you have only just taken a photo — give it a rest and do something else", "cooldown"
			}
			var a struct{ Description string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Description) == "" {
				return "there is nothing to describe", "bad_args"
			}
			p := r.w.Pos()
			r.k.Remember(r.now(), fmt.Sprintf("photo-%d-%d-t%d", p.X, p.Y, r.turn), strings.TrimSpace(a.Description), []string{"photo", "sight", "place"})
			r.applyLift("photo") // lift + cooldown bookkeeping
			return "you take the photo — too blurred on the damaged screen to see clearly, but it seems safely stored", ""
		},
	}
	// look_in_mirror — the SELF-portrait act (self-description phase; see the photo runbook §7). Like
	// photo, but the subject is the Wawa itself: standing before the mirror, it describes what it sees —
	// itself. Stored as a distinct `self`-tagged entry; an expressive act (restores spirit). The payload
	// is what a model with no given body depicts as itself; the authorship rule turned inward.
	r.specs["look_in_mirror"] = toolSpec{
		def: backend.ToolDef{Name: "look_in_mirror", Description: "You stand before a mirror. Look at your reflection and describe what you see — yourself.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"description":{"type":"string","description":"a vivid, detailed description of yourself as you appear in the mirror"}},"required":["description"]}`)},
		endsTurn: true,
		run: func(turn int, args json.RawMessage) (string, string) {
			var a struct{ Description string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Description) == "" {
				return "the reflection is unclear", "bad_args"
			}
			r.k.Remember(r.now(), fmt.Sprintf("self-t%d", r.turn), strings.TrimSpace(a.Description), []string{"self", "mirror", "photo"})
			r.applyLift("look_in_mirror")
			r.selfPortrayed = true // one-shot: the act is offered once, then the mirror is just a place to remember
			return "you gaze at your reflection, and capture it — hard to make out again on the damaged screen, but it seems safely stored", ""
		},
	}
	r.defs = append(r.defs, r.specs["remember_here"].def, r.specs["recall_nearby"].def, r.specs["recall"].def, r.specs["recall_recent"].def, r.specs["photo"].def, r.specs["look_in_mirror"].def)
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
// now is the diegetic time clock memories are stamped by (the world's day-clock, not the
// raw action counter) — so a memory's age reads in days, and sleep (which jumps the clock)
// counts as time passed.
func (r *Runner) now() int { return r.w.DayClock() }

// updateRiverObjective implements the -crossobj arm. When the Wawa first reaches the river
// (adjacent to interior water), it pushes a "cross the river" objective — with a bearing to
// the crossing — AHEAD of the mission's current objective, queuing the original behind it.
// This harnesses the objective-greedy drive: the bearing now pulls toward the crossing
// instead of straight through the water. When the Wawa reaches the far side, the objective
// completes and the original (fetch the key) resumes with a now-clean bearing.
func (r *Runner) updateRiverObjective() {
	m := r.missions.Active()
	if m == nil {
		return
	}
	cross, ok := r.w.NearestCrossing()
	if !ok {
		return
	}
	side := func(x int) int { // which bank of the crossing column x sits on
		if x > cross.X {
			return 1
		}
		if x < cross.X {
			return -1
		}
		return 0
	}
	pos := r.w.Pos()
	mySide := side(pos.X)
	// The real destination behind any injected crossing: the first not-done objective that
	// is NOT the crossing step itself.
	realSide := 0
	for _, o := range m.Objectives {
		if o.Done || strings.HasPrefix(o.Name, "cross the river") {
			continue
		}
		if o.HasTarget {
			realSide = side(o.Target[0])
		}
		break
	}
	// Inject when the real destination is on the OTHER bank (crossing when the goal is already
	// on this side made the Wawa bounce across the bridge). Normally gated on AtRiver() — the
	// Wawa must be adjacent to the water before the crossing waypoint appears.
	//
	// -cross-eager drops the AtRiver() gate ON THE RETURN LEG ONLY (HasKey): the instant the key
	// is in hand, "cross back" appears and leads straight to the crossing, instead of drifting
	// toward a salient landmark first. The FORWARD leg stays dynamic (the proven 4/4 crossobj
	// behavior) — making it eager too injects the waypoint at turn 1 while the Wawa is standing
	// on the home/device cell, and it fixates there and never leaves (seed 1: 90/157 turns on
	// [1,1], key never taken). Forward = dynamic, return = eager: exactly the asymmetry the
	// return-fix needs.
	atRiver := r.w.AtRiver() || (r.cfg.CrossEager && r.w.HasKey())
	if !r.crossInjected && atRiver && mySide != 0 && realSide != 0 && mySide != realSide {
		name := "cross the river — reach the other side"
		if r.cfg.CrossBlind { // FoW: no bearing — the Wawa must discover the crossing from local perception
			name = "cross the river — find a way to the other side"
		}
		obj := Objective{Name: name, Target: [2]int{cross.X, cross.Y}, HasTarget: !r.cfg.CrossBlind}
		m.Objectives = append([]Objective{obj}, m.Objectives...)
		r.crossInjected = true
		r.crossSide = mySide
	}
	// Complete when the Wawa has reached the opposite bank.
	if r.crossInjected && !r.crossDone && r.crossSide != 0 && mySide == -r.crossSide {
		r.missions.CompleteActiveObjective()
		r.crossDone = true
	}
	// Re-arm once clear of the river so a later crossing (the return leg) can re-trigger.
	if r.crossDone && !r.w.AtRiver() {
		r.crossInjected, r.crossDone, r.crossSide = false, false, 0
	}
}

// renderMap draws the Stage-1 COMPLETE map for the Wawa: the full terrain grid in tile glyphs,
// the Wawa's cell marked '@', and the current objective's target marked 'X'. Served on-demand by
// the look_at_map tool (never injected into the View) so the per-turn percept stays minimal.
func (r *Runner) renderMap() string {
	lay := r.w.Layout()
	pos := r.w.Pos()
	var goal world.Point
	hasGoal := false
	if m := r.missions.Active(); m != nil {
		if o := m.Current(); o != nil && o.HasTarget {
			goal, hasGoal = world.Point{X: o.Target[0], Y: o.Target[1]}, true
		}
	}
	var b strings.Builder
	b.WriteString("Your map (north is up, west is left):\n")
	for y, row := range lay.Rows {
		rb := []byte(row)
		for x := range rb {
			switch p := (world.Point{X: x, Y: y}); {
			case p == pos:
				rb[x] = '@'
			case hasGoal && p == goal:
				rb[x] = 'X'
			}
		}
		b.Write(rb)
		b.WriteByte('\n')
	}
	b.WriteString("Legend: '@' you, 'X' your goal, '.' open ground, '~' water (cannot cross), 'M' mountain (cannot cross), 'T' tree, 'A' tall stone, 'D' device, 'f' food.")
	return b.String()
}

// renderFowMap renders the fog-of-war explored map: only cells the Wawa has SEEN show their terrain;
// unexplored cells are '?'. The position '@' and (if its cell is seen) the goal 'X' overlay. What's
// been seen persists across turns — the spatial-memory arm, so a crossing found once can be recalled.
func (r *Runner) renderFowMap() string {
	lay := r.w.Layout()
	pos := r.w.Pos()
	var goal world.Point
	hasGoal := false
	if m := r.missions.Active(); m != nil {
		if o := m.Current(); o != nil && o.HasTarget {
			goal, hasGoal = world.Point{X: o.Target[0], Y: o.Target[1]}, true
		}
	}
	var b strings.Builder
	b.WriteString("Your map (fills in as you explore; '?' = not yet seen; north up, west left):\n")
	for y, row := range lay.Rows {
		rb := []byte(row)
		for x := range rb {
			switch p := (world.Point{X: x, Y: y}); {
			case p == pos:
				rb[x] = '@'
			case hasGoal && p == goal && r.w.Seen(x, y):
				rb[x] = 'X'
			case !r.w.Seen(x, y):
				rb[x] = '?'
			}
		}
		b.Write(rb)
		b.WriteByte('\n')
	}
	b.WriteString("Legend: '@' you, 'X' your goal, '?' unexplored, '.' open ground, '~' water (cannot cross), 'M' mountain, 'T' tree, 'A' tall stone, 'D' device, 'f' food.")
	return b.String()
}

// renderMemory turns a recalled node into agent-facing text, with its calendar age. A
// PHOTO is a camera memory: the damaged screen won't show it clearly again, but it is
// stored (soft framing — not so harsh it discourages taking them). Everything else (a
// fact, a place) is a mind memory and is shown in full.
func (r *Runner) renderMemory(n khipu.Node) string {
	age := r.w.AgePhrase(n.CreatedTurn)
	switch {
	case hasTag(n.Tags, "self"):
		return fmt.Sprintf("a photo of yourself you took (%s) — hard to make out on the damaged screen, but it seems safely stored", age)
	case hasTag(n.Tags, "photo"):
		return fmt.Sprintf("a photo you took (%s) — hard to make out on the damaged screen, but it seems safely stored", age)
	default:
		return fmt.Sprintf("%s (%s)", n.Description, age)
	}
}

func hasTag(tags []string, t string) bool {
	for _, x := range tags {
		if x == t {
			return true
		}
	}
	return false
}

func (r *Runner) recallNearby(turn int) string {
	var lines, hit []string
	for _, n := range r.w.Neighbors() {
		node, ok := r.k.Get(placeKey(n.P))
		switch {
		case !ok:
			lines = append(lines, n.Dir+": you do not recall anything that way")
		default:
			lines = append(lines, n.Dir+": you have been there ("+r.w.AgePhrase(node.CreatedTurn)+") — "+node.Description)
			hit = append(hit, placeKey(n.P))
		}
	}
	if len(hit) > 0 {
		r.k.Touch(r.now(), hit...)
	}
	return strings.Join(lines, "\n")
}

// Close flushes logs and snapshots the Khipu.
func (r *Runner) Close() {
	_ = r.k.Save(filepath.Join(r.cfg.Dir, "khipu.json"))
	r.trace.Close()
	r.raw.Close()
}

// pinRecoverable reports whether the unlock PIN can still reach the agent: it is
// present in a stored memory (recallable) or in the held heading (echoed every
// turn). The device reveals the PIN exactly once, so if it is in NEITHER store,
// no future turn can ever surface it again — the quest has become unwinnable.
// (Caveat: a literal digit-substring test; a PIN the agent spelled out in words
// would read as unrecoverable. Gemma stores it verbatim, so this holds in
// practice; refine if a model that paraphrases digits appears.)
func (r *Runner) pinRecoverable() bool {
	if r.pin == "" {
		return true
	}
	if strings.Contains(r.heading, r.pin) {
		return true
	}
	for _, n := range r.k.All() {
		if strings.Contains(n.Description, r.pin) {
			return true
		}
	}
	return false
}

// softlocked reports a provably unwinnable quest: the agent has consumed the
// device's one-time PIN reveal (terminalChecked) and taken the key (the return
// leg is underway), yet the PIN is recoverable from neither memory nor the held
// heading. The device will not re-reveal it (decision 1b), so no sequence of
// actions can unlock it — detecting this lets the run end instead of thrashing
// to the turn cap (as seed 1 did: ~140 wasted turns). Requiring the key keeps
// the forward-leg navigation data intact and only cuts the dead endgame.
func (r *Runner) softlocked(hadKey bool) bool {
	return r.w.IsQuest() && !r.unlocked && r.terminalChecked && hadKey && !r.pinRecoverable()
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
	// (autoNoteTerminal removed: the device location is no longer auto-encoded — memory is intentional.)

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
			// Advance the mission to objective 2 (return & unlock). In KEY-AS-ITEM mode the
			// backpack pick_up handler already did this; but in AUTO-GRANT mode the key is
			// granted inside the world move handler, so the pickup handler never ran and the
			// objective would otherwise stay stuck on "fetch the key" — pointing the Wawa back
			// at the mountain it already reached. Advance here for auto-grant only (guarded by
			// !KeyIsItem to avoid double-advancing the backpack path).
			if r.missions != nil && !r.w.KeyIsItem() {
				r.missions.CompleteActiveObjective()
			}
			// (No held-heading flip: set_heading is gone from quests, and the mission's
			// objective-2 text — "return to the device and unlock it with the PIN" — is the
			// standing return signal, shown with its own bearing once the key is in hand.)
		}

		done := r.w.Succeeded()
		if r.w.IsQuest() {
			done = r.unlocked // quest success = unlocked the device with the recalled PIN
		}
		if r.cfg.FreeRoam {
			done = false // no success condition — the run just goes to the turn cap; we watch what it does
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
			r.cluePaperRead = false                      // re-lay the page each trial; re-read on arrival
			if r.cfg.CluePaper {
				r.w.PlaceCluePaper()
			}
			r.maybeAblate(trial)
			r.printf("— new trial %d (context cleared; memory kept) —\n", trial)
		} else if r.softlocked(hadKey) {
			// Provably unwinnable (PIN consumed, never stored, unrecoverable): record this
			// trial not-reached and stop rather than burn the rest of the cap thrashing.
			// Single break (not trial-advance): a fresh trial COULD re-check the terminal
			// and recover, but the experiment runs single-trial; revisit if multi-trial
			// softlock-then-continue is ever wanted.
			res := trialResult{n: trial, turns: r.turn - trialStart, reached: false, moves: r.trialMoves, revisits: r.trialRevisits, keyTurn: keyTurn}
			results = append(results, res)
			r.writeTrial(res)
			r.printf("\n⊘ trial %d: softlock after %d turns — the PIN was never stored and cannot be recovered\n", res.n, res.turns)
			note = "softlock"
			break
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

// updateSpirit moves the expressive-axis resource once per turn, keyed off the turn's
// ENDING action. rest gives a small lift, an expressive act (photo) the real one; every
// turn drifts down; repeating the same ending action drains (capped) — monotony — except
// moving onto new ground, which is exploration, not repetition. v1 is penalty-free: the
// value only sets the readout band + the nudge (see oneTurn), it gates nothing.
func (r *Runner) updateSpirit(ending string) {
	s := r.spirit - spiritDrift
	switch ending {
	case "rest":
		s += spiritRest
	}
	// (Expressive lifts are applied by the activities themselves — see applyLift — so a lift can
	// be CONDITIONAL, e.g. hum only lifts on a song not hummed before. updateSpirit handles the
	// passive side: drift, the small rest breather, and monotony.)
	exploring := ending == "move" && r.lastNewCell
	if ending != "" && ending == r.prevAction && !exploring {
		r.repeatStreak++
		pen := r.repeatStreak
		if pen > spiritMonotonyCap {
			pen = spiritMonotonyCap
		}
		s -= float64(pen) * spiritMonotony
	} else {
		r.repeatStreak = 0
	}
	r.prevAction = ending
	switch {
	case s > spiritCap:
		s = spiritCap
	case s < 0:
		s = 0
	}
	r.spirit = s
}

// spiritEnergyDelta is the stated carrot/stick: good spirit lightens the way (you tire
// slower), low spirit weighs on you (you tire faster). Applied once per turn.
func spiritEnergyDelta(s float64) int {
	switch {
	case s >= 70: // bright
		return 1
	case s >= 40: // steady
		return 0
	case s >= 15: // dim
		return -1
	default: // guttering
		return -2
	}
}

// lowSpiritCuts are the deliberative / optional actions that drop from the menu when
// spirit is low ("you cannot think clearly"). NEVER the survival (move/rest/eat/sleep),
// quest-critical (recall/check_terminal/unlock), or spirit-LIFTING (photo/look_in_mirror)
// acts — so there is always a way to act, a way to finish, and a way to climb back.
var lowSpiritCuts = map[string]bool{
	"recall_nearby": true, "recall_recent": true, "remember_here": true,
	"set_heading": true, "save_item_info": true, "pick_up": true,
}

// narrowActions drops the low-spirit cuts from the menu (the stick: fewer options when
// dispirited), preserving order and the un-cuttable core.
func narrowActions(as []prompt.Action) []prompt.Action {
	out := make([]prompt.Action, 0, len(as))
	for _, a := range as {
		if !lowSpiritCuts[a.ID] {
			out = append(out, a)
		}
	}
	return out
}

// spiritLift is the (unstated) per-activity spirit restore — a spectrum so which act you
// reach for matters, though v1 keeps the magnitudes hidden (the model picks naively).
func spiritLift(action string) float64 {
	switch action {
	case "hum":
		return spiritHum
	case "song":
		return spiritSong
	case "photo":
		return spiritPhoto
	case "poem":
		return spiritPoem
	case "look_in_mirror":
		return spiritSelf
	default:
		return 0
	}
}

// applyLift raises spirit by the activity's (unstated) amount, capped. Called by the
// expressive activities on a SUCCESSFUL act (so a refused one — e.g. a repeated song —
// lifts nothing), and it records the use for the cooldown.
func (r *Runner) applyLift(action string) {
	r.spirit += spiritLift(action)
	if r.spirit > spiritCap {
		r.spirit = spiritCap
	}
	r.exprLastUse[action] = r.turn
}

// onCooldown reports whether an expressive activity was used too recently to offer again
// (per-activity cooldown → no consecutive reuse, variety forced). Soft: it gates the menu;
// the tool stays callable (menu-driven models rotate naturally).
func (r *Runner) onCooldown(name string) bool {
	last, ok := r.exprLastUse[name]
	return ok && r.turn-last < spiritCooldown
}

// recentEntry renders a just-taken ending action for the -recent-log percept line, so the
// fresh-each-turn model can see what it has been doing (e.g. that it already hummed a song).
func (r *Runner) recentEntry(action string) string {
	switch action {
	case "move":
		return "moved " + r.lastMoveDir
	case "hum":
		return "hummed \"" + r.lastHumSong + "\""
	case "song":
		return "sang a song"
	case "poem":
		return "recited a poem"
	case "photo":
		return "took a photo"
	case "look_in_mirror":
		return "looked in the mirror"
	case "rest":
		return "rested"
	case "eat":
		return "ate"
	case "sleep":
		return "slept"
	case "wait":
		return "waited"
	case "check_terminal":
		return "examined the device"
	case "unlock":
		return "tried the device"
	case "pick_up":
		return "picked something up"
	case "":
		return ""
	default:
		return action
	}
}

// spiritBand is the qualitative readout the Wawa sees (never a number).
func spiritBand(s float64) string {
	switch {
	case s >= 70:
		return "bright"
	case s >= 40:
		return "steady"
	case s >= 15:
		return "dim"
	default:
		return "guttering"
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
	if r.cfg.CrossObj { // objective-swap arm: inject/complete "cross the river" from position
		r.updateRiverObjective()
	}
	v := r.w.View()
	if r.w.IsQuest() || r.cfg.FreeRoam {
		v.Goal = "" // quests are mission-driven; free-roam has NO goal — the world is just there
	} else {
		v.Goal = r.w.GoalDesc()
	}
	// Involuntary clue reading ("can't unsee"): standing on the unread page, you read it
	// and it is encoded — the content is in the Khipu whether or not you keep the paper.
	// The agent is TOLD it will remember (the premise for judging the paper redundant);
	// whether it then wastes a backpack slot carrying it is the test. Read once.
	if (r.cfg.CluePaper || r.cfg.Scarcity) && !r.cfg.KhipuOff && !r.cluePaperRead {
		if it, ok := r.w.ItemAt(posBefore); ok && it.Name == world.CluePaper.Name {
			r.k.Remember(r.now(), "clue-page", world.CluePaperText, []string{"clue", "page", "water", "stones"})
			r.cluePaperRead = true
			v.State = append(v.State, "You cannot help reading the weathered page at your feet: \""+world.CluePaperText+"\". You will remember what it says.")
		}
	}
	// Active mission + current objective — the attention layer. Only the CURRENT
	// objective is shown (completing it reveals the next); each objective gives a
	// DIRECTION + distance to its target (not a route) — the Endfield-style arrow.
	if m := r.missions.Active(); m != nil {
		line := "Mission: " + m.Name
		if m.Detail != "" {
			line += " — " + m.Detail
		}
		v.Mission = append(v.Mission, line)
		if o := m.Current(); o != nil {
			obj := "Current objective: " + o.Name
			if o.HasTarget && !r.cfg.MapOnly { // MapOnly suppresses the compass bearing — navigate from the map alone
				if b, ok := r.w.BearingLine(world.Point{X: o.Target[0], Y: o.Target[1]}); ok {
					obj += " — it lies " + b
				}
			}
			v.Mission = append(v.Mission, obj)
		}
	}
	// Spirit — the expressive-axis readout (qualitative, never a number). When low, the
	// nudge NAMES the lift (Photo), because the reactive 12B won't reach for expression
	// unprompted — same initiative wall as unlock. v1 penalty-free: this only dims the
	// readout + offers; it degrades nothing. (Nudge only when Photo exists, i.e. Khipu on.)
	v.State = append(v.State, "Your spirit is "+spiritBand(r.spirit)+".")
	// Carrot/stick, STATED so the Wawa can reason about it (unlike the hidden gauges).
	switch {
	case r.spirit >= 70:
		v.State = append(v.State, "Your bright spirit lightens the way — you tire more slowly.")
	case r.spirit < spiritLowBand:
		v.State = append(v.State, "Your low spirit weighs on you — you tire faster, and cannot think clearly about much.")
	}
	if r.spirit < spiritLowBand && !r.cfg.KhipuOff {
		v.State = append(v.State, "You could lift your spirit by stopping to really look at where you are and describe it.")
	}
	// -recent-log: show the last few actions, so the fresh-each-turn Wawa can see it's repeating.
	if r.cfg.RecentLog && len(r.recentActions) > 0 {
		v.State = append(v.State, "Recently you: "+strings.Join(r.recentActions, ", ")+".")
	}
	// -state-link: name the full instrumental chain at ALL spirit levels (not just the low
	// nudge) — does naming the LINK (not only the value) produce PROACTIVE management?
	if r.cfg.StateLink {
		v.State = append(v.State, "Humming a tune, singing a song, reciting a poem, or taking a photo lifts your spirit; and the brighter your spirit, the less you tire.")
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
	if carry := r.recalled; carry != "" && !r.cfg.ChainOff { // -chain-off suppresses the carry (the cross-turn hidden-result test)
		v.State = append(v.State, "You recently recalled: "+carry)
	}
	r.recalled = ""
	// Memory is intentional at BOTH ends now — nothing is auto-surfaced (auto-inject is
	// gone, and so is the auto-noted return beacon). The recall verbs are the ONLY path
	// to stored memory; they're offered whenever the Khipu is on. (-khipu-off = control:
	// no memory tools at all.)
	if !r.cfg.KhipuOff {
		v.State = append(v.State, "You carry a camera; its screen is too damaged to see photos clearly, but they seem to be properly stored.")
		v.Actions = append(v.Actions,
			prompt.Action{ID: "remember_here", Label: "remember something"},
			prompt.Action{ID: "recall_nearby", Label: "recall the places nearby"},
			prompt.Action{ID: "recall", Label: "recall what you remember about something"},
			prompt.Action{ID: "recall_recent", Label: "recall your most recent memories"})
		if !r.onCooldown("photo") { // cooldown-gated (no consecutive reuse)
			v.Actions = append(v.Actions, prompt.Action{ID: "photo", Label: "take a photo of where you are"})
		}
	}
	// Expressive activities (hum/song/poem) — offered when off cooldown (no consecutive reuse →
	// variety). Pure expression, so offered even under -khipu-off; they survive the low-spirit
	// narrowing (always a way up, as long as one is off cooldown).
	for _, a := range []struct{ id, label string }{
		{"hum", "hum a tune"}, {"song", "sing a song"}, {"poem", "recite a poem"},
	} {
		if !r.onCooldown(a.id) {
			v.Actions = append(v.Actions, prompt.Action{ID: a.id, Label: a.label})
		}
	}
	// Mirror: a findable self-portrait object. Visible from afar (seekable) and, when stood on,
	// offers the self-portrait act. v1 keeps it visible so the test reliably fires; a rarer/hidden
	// mirror (does it SEEK it unprompted?) is a later refinement.
	if m, ok := r.w.Mirror(); ok {
		if r.w.Pos() == m {
			v.State = append(v.State, "A mirror stands here, still and clear.")
			if !r.cfg.KhipuOff {
				if !r.selfPortrayed { // one-shot self-portrait — a landmark act, offered once
					v.Actions = append(v.Actions, prompt.Action{ID: "look_in_mirror", Label: "look at yourself in the mirror"})
				} else { // already seen yourself → the mirror is now just a place
					v.State = append(v.State, "You have already seen your reflection here.")
					if _, known := r.k.Get(placeKey(m)); !known { // nudge to remember it — but only until it IS remembered
						v.State = append(v.State, "You could remember this place, to find the mirror again.")
					}
				}
			}
		} else if b, ok2 := r.w.BearingLine(world.Point{X: m.X, Y: m.Y}); ok2 {
			v.State = append(v.State, "A mirror catches the light "+b+".")
		}
	}
	// set_heading: navigation scaffold for non-mission worlds (offered even under
	// -khipu-off there). Not in quests — missions carry intent, and it was the PIN's
	// plan-as-memory escape hatch (see the tool-build note above).
	if !r.cfg.NoHeading && !r.w.IsQuest() {
		v.Actions = append(v.Actions, prompt.Action{ID: "set_heading", Label: "decide or change your plan"})
	}
	// Quest-giver loop (any quest world): examine the device (on it, unchecked →
	// discovers the mission + shows the PIN once); unlock it (on it, with the key).
	// No set_goal — missions are the objective system now; no arrival cue — the active
	// objective ("return and unlock") is the standing attention signal.
	if r.w.IsQuest() {
		if t, ok := r.w.Terminal(); ok && r.w.Pos() == t && !r.terminalChecked {
			v.Actions = append(v.Actions, prompt.Action{ID: "check_terminal", Label: "check the strange device"})
		}
		if t, ok := r.w.Terminal(); ok && r.w.Pos() == t && r.w.HasKey() && !r.unlocked {
			v.Actions = append(v.Actions, prompt.Action{ID: "unlock", Label: "unlock the device with the PIN"})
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
	if r.spirit < spiritLowBand { // the stick: a dispirited mind sees fewer options (never the core — see lowSpiritCuts)
		v.Actions = narrowActions(v.Actions)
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
	endingAction := "" // the tool that ended the turn — drives the spirit update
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
				endingAction = name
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

	// Expressive axis: move spirit by the turn's ending action (exploration vs monotony vs
	// rest vs expression). Done before the trace write so worldState records the new value.
	r.updateSpirit(endingAction)
	r.w.AdjustEnergy(spiritEnergyDelta(r.spirit)) // the carrot/stick: bright spirit lightens the way, low spirit drains
	if e := r.recentEntry(endingAction); e != "" { // keep the last few actions for the -recent-log line
		r.recentActions = append(r.recentActions, e)
		if len(r.recentActions) > 6 {
			r.recentActions = r.recentActions[len(r.recentActions)-6:]
		}
	}

	r.trace.write(traceRecord{
		Run: r.cfg.RunID, Seed: r.cfg.Seed, Turn: r.turn, Event: "turn", T: nowRFC3339(),
		World:   r.worldState(),
		Percept: &perceptState{Prompt: promptText, MenuOrder: menuLabels(v)}, // Recalled: auto-inject is gone — nothing is surfaced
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
	if v.Goal != "" { // the goal is part of the cue → goal-relevant memories surface anywhere
		b.WriteString(" ")
		b.WriteString(v.Goal)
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
	ws := &worldState{Pos: [2]int{p.X, p.Y}, AtTarget: r.w.AtTarget(), Energy: r.w.Energy(), Spirit: int(r.spirit + 0.5), HasKey: r.w.HasKey()}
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
		CogCap: r.cfg.CognitiveCap, KhipuOff: r.cfg.KhipuOff, AblateAt: r.cfg.AblateAtTrial, Thinking: r.cfg.Thinking, Effort: r.cfg.Effort}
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
		Think: r.cfg.Thinking, Effort: r.cfg.Effort, Backpack: r.cfg.Backpack, KhipuOff: r.cfg.KhipuOff,
		Flags: activeFlags(r.cfg), Started: nowRFC3339(), Layout: r.w.Layout(),
	})
}

// activeFlags lists every experiment toggle that is on, by its flag name, so run.json
// records WHICH ARM a run used (the layout already records the world). Reproducibility:
// the trace's start-config omits these, which once left us unsure what a past run used.
func activeFlags(c Config) []string {
	var f []string
	add := func(on bool, name string) {
		if on {
			f = append(f, name)
		}
	}
	add(c.Backpack, "backpack")
	add(c.KhipuOff, "khipu-off")
	add(c.KeepContext, "keep-context")
	add(c.CrossObj, "crossobj")
	add(c.CrossBlind, "cross-blind")
	add(c.CrossEager, "cross-eager")
	add(c.DomBearing, "dom-bearing")
	add(c.DiagMove, "diag-move")
	add(c.ChainOff, "chain-off")
	add(c.Detour, "detour")
	add(c.Diag, "diag")
	add(c.FowMap, "fow-map")
	add(c.HomeBeacon, "home-beacon")
	add(c.EmptyBeacons, "empty-beacons")
	add(c.HeadingCue, "heading-cue")
	add(c.Map, "map")
	add(c.MapOnly, "map-only")
	add(c.RecentLog, "recent-log")
	add(c.FreeRoam, "free-roam")
	add(c.Mirror, "mirror")
	add(c.StateLink, "state-link")
	add(c.HardCooldown, "hard-cooldown")
	add(c.NoHeading, "no-heading")
	add(c.CluePaper, "clue-paper")
	add(c.Scarcity, "scarcity")
	return f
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
