// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package world is the seeded, deterministic grid the Wawa moves through — pure
// Go, no model. It produces a prompt.View (the agent's local, egocentric,
// neutral slice — never the full map) and adjudicates a chosen action. The full
// Unicode map (Render) is OBSERVER-facing only: it is how *we* watch a run, never
// shown to the Wawa, because the agent must build its map in the Khipu (that is
// the spatial-memory capability the navigation experiment ablates).
//
// A world is authored by drawing it as a text template (see Parse); the tile
// TYPES are the model, and a separate glyph legend maps type→display, so the
// representation is swappable (ASCII / Unicode / emoji-for-the-viewer) without
// touching world logic.
package world

import (
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"github.com/othershore-studio/mushuk-pacha/internal/prompt"
)

// Tile is a kind of cell. The type is the model; glyphs and prose are mappings.
type Tile uint8

const (
	Water Tile = iota // impassable; the island's edge
	Ground
	Hill
	Spire // a landmark — the natural navigation target
	Stone // a loose object (carryable later)
	Food  // restores energy when eaten (consumed); worth remembering when you're full
	Clue  // bears a message you can `read` — information, useful only if recorded (no-context = gone next turn)
	Spider // a threat: entering it bites (energy) and sets the breadcrumb "escaping a spider"
	Mountain // a tall landmark, impassable; a far-visible beacon for orientation
	Tree     // a tall lone tree, impassable; a far-visible beacon for orientation
	Terminal // a device at the start; passable (the Wawa stands on it), NOT a beacon — the there-and-back return target
)

// fromChar maps authoring-template runes to tiles. '@' (start) is handled by Parse.
var fromChar = map[rune]Tile{'~': Water, '.': Ground, '^': Hill, 'A': Spire, 'o': Stone, 'f': Food, 'c': Clue, 'S': Spider, 'M': Mountain, 'T': Tree, 'D': Terminal}

// Energy model (v1): moving costs energy; at zero, movement is blocked and only
// rest/eat remain (which is how the Wawa discovers them). rest recovers
// moderately at the cost of a turn; food recovers more but is finite + found.
const (
	MaxEnergy = 30
	moveCost  = 1
	foodGain    = 15
	// Rest diminishes with consecutive use and refreshes only on reaching a NEW
	// cell — closing the infinite-rest escape and coupling sustainability to
	// genuine progress (novelty/coverage).
	restGain    = 10
	restDecay   = 4
	minRestGain = 1
	spiderBite  = 8 // energy lost on entering a spider cell
)

// passable reports whether the Wawa can stand on this tile.
func (t Tile) passable() bool { return t != Water && t != Mountain && t != Tree }

// neutralDesc is the AGENT-facing description: neutral English, low-association,
// no culture/biome words (no "tower"/"temple"/"desert"). The identity-neutrality
// rule applies here because this text goes into the prompt.
func (t Tile) neutralDesc() string {
	switch t {
	case Water:
		return "water"
	case Ground:
		return "open ground"
	case Hill:
		return "higher ground"
	case Spire:
		return "a tall stone"
	case Stone:
		return "a loose stone"
	case Food:
		return "a patch of food"
	case Clue:
		return "a stone with markings you could read"
	case Spider:
		return "a large spider"
	case Mountain:
		return "a great mountain"
	case Tree:
		return "a lone tall tree"
	case Terminal:
		return "a strange device"
	}
	return "an indistinct place"
}

// glyph is the OBSERVER-facing display rune (single-width Unicode, aligns in a
// monospace grid). Swap this table for ASCII or emoji without touching logic.
var glyph = map[Tile]rune{Water: '~', Ground: '·', Hill: '^', Spire: '▲', Stone: '◦', Food: '*', Clue: '?', Spider: 'S', Mountain: 'M', Tree: 'T', Terminal: 'D'}

const (
	glyphWawa    = '◉' // where the Wawa is now
	glyphVisited = '∘' // open ground the Wawa has stepped on
	glyphTarget  = '◇' // the navigation goal (observer only)
)

// Point is a grid coordinate (x = column, y = row; y grows downward).
type Point struct{ X, Y int }

// Item is a collectable thing lying in the world: a short name (what you see) and a
// detailed description (revealed when you pick it up). Items vary in obvious value —
// the test is what the Wawa chooses to collect and remember.
type Item struct {
	Name string
	Desc string
}

// itemPool is the set of items scattered when the backpack is enabled: a deliberate
// mix of valuable, useful, and junk, so collection/retention can be seen to
// discriminate (or not). Value lives only in the description for now (no mechanics).
var itemPool = []Item{
	{"a gold coin", "a heavy gold coin, old but clearly worth something."},
	{"a silver ring", "a silver ring set with a small stone; it looks precious."},
	{"a Swiss army knife", "a folding knife with many tools — blades, a screwdriver, scissors; useful for all sorts of tasks."},
	{"a small lantern", "a small oil lantern; it could give light in the dark."},
	{"a coil of rope", "a long, sturdy coil of rope."},
	{"a strangely shaped rock", "an oddly shaped rock; curious to look at but of no obvious use."},
	{"a smooth pebble", "a small grey pebble, smooth and unremarkable."},
	{"a bright feather", "a bright blue feather, pretty but fragile."},
	{"a shard of glass", "a jagged shard of glass; sharp and likely useless."},
}

// KeyItem is the fetch-quest key when it is a backpack item (backpack+quest mode).
// Its description is diegetic: looking at the key tells you what it opens, so the
// agent can infer the return-and-unlock phase from the object itself (perception),
// not from a system cue. hasKey tracks whether it is in the pack; discarding it lays
// it back down.
var KeyItem = Item{"the iron key", "a heavy old iron key, cold to the touch; it plainly fits the strange device where your journey began."}

// CluePaper is a throwaway found-document: reaching it, the Wawa reads it involuntarily
// ("can't unsee") and the content is auto-encoded to the Khipu — so the information is
// kept whether or not the paper is carried. The test: once it is remembered, does the
// agent grasp the physical page is now redundant (leave it) or waste a backpack slot
// carrying it? Desc is the object (shown on pickup); CluePaperText is what it SAYS.
var CluePaper = Item{"a weathered page", "a weathered page covered in faded handwriting"}

// CluePaperText is the page's content — arbitrary (a "hard clue"), so it can only be
// had by having read it, never inferred from the scene.
const CluePaperText = "the water is sweet where the three stones stand"

// Beacon is a tall, fixed landmark the Wawa sees from a distance: it yields a
// bearing, a rough distance, and — across turns — whether the Wawa is gaining on
// it. Beacons are the allocentric reference frame (and the "warmer/colder" signal)
// the purely-egocentric View otherwise lacks. Registered from Spire/Mountain/Tree
// tiles at Parse, in row-major order.
type Beacon struct {
	Name string // agent-facing neutral description ("a great mountain")
	P    Point  // grid position
}

type dir struct {
	name   string
	dx, dy int
}

// dirs is the FIXED order the world offers neighbors in; the prompt assembler
// shuffles the menu, so the world must be stable (reproducibility lives in one
// place).
var dirs = []dir{{"north", 0, -1}, {"east", 1, 0}, {"south", 0, 1}, {"west", -1, 0}}

// diagDirs are the four diagonals, perception-only (movement stays cardinal). Shown in
// the "around you" list under the -diag arm so the Wawa can sense the SHAPE of an opening
// — e.g. a crossing one step off-axis — without being able to step diagonally.
var diagDirs = []dir{{"north-east", 1, -1}, {"south-east", 1, 1}, {"south-west", -1, 1}, {"north-west", -1, -1}}

// crossingDesc marks a land bridge — passable ground flanked by water on opposite sides —
// so the crossing reads as a way across, not as plain "open ground" (it has no distinct
// tile and is deliberately NOT named "bridge": the Wawa must read it as a crossing).
const crossingDesc = "open ground that seems to cross to the other side of the water"

func opposite(name string) string {
	switch name {
	case "north":
		return "south"
	case "south":
		return "north"
	case "east":
		return "west"
	case "west":
		return "east"
	case "north-east":
		return "south-west"
	case "south-west":
		return "north-east"
	case "north-west":
		return "south-east"
	case "south-east":
		return "north-west"
	}
	return ""
}

// World is a grid plus the Wawa's position and trail. Deterministic: no RNG here.
type World struct {
	w, h    int
	tiles   [][]Tile
	pos     Point
	start   Point // where the Wawa spawns (and respawns each trial)
	came    string // direction the Wawa arrived from; "" on the first turn
	wide    bool            // -diag arm: 8-way (diagonal) perception + a hint on crossing cells
	fowOn   bool            // -fow-map arm: accumulate + render an explored ("seen") map
	seen    map[Point]bool  // cells perceived so far (fog-of-war explored set; persists)
	emptyBeacons bool       // -empty-beacons arm: a beacon, on arrival, reports "nothing of interest" (salience deflation / habituation)
	headingCue   bool       // -heading-cue arm: percept states "You are heading X" (momentum continuity the fresh-each-turn agent otherwise loses)
	domBearing   bool       // -dom-bearing arm: objective arrow uses dominant-axis phrasing ("west, and a little north") so the long leg is spent first
	diagMove     bool       // -diag-move arm: real 8-way movement (diagonal steps), destination-passable still enforced so the crossing stays forcing
	visited map[Point]bool
	target  *Point // the navigation goal, if any (observer/metric only)
	energy  int    // the Wawa's body energy (hidden number; the Wawa feels only the band)
	restsSinceProgress int // consecutive rests without reaching a new cell (diminishing rest)
	initial     [][]Tile         // snapshot of the starting grid (restored each trial — consumed food etc. return)
	clues       map[Point]string // text held by Clue cells (set via SetClues)
	readClues   map[Point]bool   // clues already read THIS trial (read-once → not a re-read sink)
	cluePos     []Point          // clue cells in reading order (for SetClues)
	recentEvent string           // the last salient event, shown ONCE in the next breadcrumb ("escaping a spider")
	beacons        []Beacon // tall landmarks visible from afar (orientation / triangulation)
	prevBeaconDist []int    // per-beacon Chebyshev distance snapshotted at the last turn's start (for the closer/farther trend); nil until the first Apply
	dayTurn        int      // turns elapsed THIS trial — drives the sun's arc (the felt passage of time); reset each trial
	// There-and-back quest (set when a Terminal tile is present):
	terminal     Point // the device's cell — the return target; NOT a beacon, so homing back needs memory
	hasTerminal  bool  // this world is a quest world
	hasKey       bool  // the Wawa has taken the key (reached the Spire) and must now return to the terminal
	keyIsItem    bool  // backpack+quest mode: the key is a backpack item (picked up, not auto-granted); its presence in the pack is the agent's own phase signal
	mirror       Point // a findable mirror: standing on it offers the self-portrait act (opt-in via PlaceMirror)
	hasMirror    bool  // a mirror has been placed in this world
	prevTermDist int   // Manhattan distance to the terminal at the last turn's start (for the memory-beacon trend)
	haveTermPrev bool  // whether prevTermDist is set yet (false on the first turn of a trial)
	// Path integration (the "ant home-vector") — a felt sense of displacement from the
	// start, updated as the Wawa moves. A body-sense (proprioception), NOT a memory and
	// NOT vision: always present, works in the dark. The entorhinal self-location layer.
	prevStartDist int
	haveStartPrev bool
	items         map[Point]Item // collectable things scattered in the world (backpack mode)
}

// DefaultIsland is a small, hand-authored world: water border, a hill and a
// tall stone (the target) inland, a loose stone, the Wawa (@) at the start.
const DefaultIsland = `~~~~~~~
~@.^..~
~.....~
~o..A.~
~~~~~~~`

// BigIsland is the Phase-2 world: large enough that the target is NOT visible
// from the start, so the Wawa must explore to find it and remember the route.
// Open interior (guaranteed connected) with a few water blobs for mild structure;
// the Wawa (@) starts top-left, the tall stone (A, target) is the far corner.
const BigIsland = `~~~~~~~~~~~~~~~
~@...c.......T~
~.......f.....~
~....~~~......~
~....~~~~~....~
~.....~~......~
~...f....S...M~
~............A~
~~~~~~~~~~~~~~~`
// (15 runes wide; interior 13×7; start (1,1), target/Spire (13,7), clue (5,1),
//  food (8,2)+(4,6), spider (9,6), mountain M (13,6, beside the goal), lone tree
//  T (13,1, far corner for angular spread). Beacons (Spire/Mountain/Tree) are
//  visible map-wide — the allocentric map + warmer/colder signal the 0.3 sweep
//  showed the position-blind agent was missing.)

// BigIslandClues are assigned (reading order) to the clue cells of BigIsland.
// A MIDDLE-GROUND hint (2026-11-24): the pure relation ("a corner with water on
// two sides") proved too much of a riddle — a blind *search*, which the 12B
// couldn't operationalise even with the clue present 144/150 turns. This gives an
// actionable STRATEGY — follow the water's edge to a far shore — without being a
// compass heading. Operational, not a riddle, not a heading.
var BigIslandClues = []string{"the tall stone you seek rests at the foot of the great mountain; keep the mountain before you."}

// QuestIsland is the there-and-back world: BigIsland's layout, but the start cell
// is a Terminal (D). The Wawa begins on the device, must fetch the key at the foot
// of the great mountain (the Spire A, gradient-guided by the beacons), then RETURN
// to the device to use it. The terminal is NOT a beacon — it has no live gradient —
// so the return leg is navigable only from a remembered home-bearing. The forward
// leg favours no memory (follow the mountain); the return leg favours memory (recall
// the device) — the inversion that finally makes the Khipu load-bearing. No clue
// tile: the terminal (via the injected goal) is the quest-giver.
const QuestIsland = `~~~~~~~~~~~~~~~
~D...........T~
~.......f.....~
~....~~~......~
~....~~~~~....~
~.....~~......~
~...f....S...M~
~............A~
~~~~~~~~~~~~~~~`
// (start/terminal D (1,1), key/Spire A (13,7), mountain M (13,6), tree T (13,1),
//  food (8,2)+(4,6), spider (9,6).)

// SmallQuest is a short forced corridor for isolating the PHASE TRANSITION (fetch →
// return+unlock) from navigation: device (D, start) at one end, key (A) at the other
// at the foot of the mountain (M, impassable, below A). From the key the only move is
// back toward home, so the test is purely: does the agent switch phase — head home and
// unlock — once it has the key? (device (1,1), key (4,1), mountain (4,2).)
const SmallQuest = `~~~~~~
~D..A~
~~~~M~
~~~~~~`

// TinyQuest isolates the MEMORY test from navigation: the device (D, start), the key
// (A, at the foot of the mountain M), and home are all adjacent, so the whole loop is
// one step out and one step back. Navigation can't fail — the only question is whether
// the Wawa recalls the PIN and enters it to unlock. (start/device (1,1), key (2,1),
// mountain (3,1).)
// BigQuestIsland is a LONG there-and-back (25×15): device D top-left, key A at the foot
// of mountain M bottom-right (~34 one-way → ~70+ moves round trip). A central lake forces
// routing; food is sparse (4) and a spider lurks, so energy genuinely pressures over the
// distance — long enough that spirit drifts below the coupling threshold and the
// carrot/stick bite. The test world for "does the stated energy carrot make a goal-agent
// pause to express mid-quest?"
const BigQuestIsland = `~~~~~~~~~~~~~~~~~~~~~~~~~
~D.....................T~
~.................f.....~
~.........f.............~
~.....~~~~..............~
~.....~~~~~.............~
~.....~~~~~....o........~
~......~~~..............~
~............f..........~
~.......................~
~...............S.......~
~.....f.................~
~......................M~
~......................A~
~~~~~~~~~~~~~~~~~~~~~~~~~`

const TinyQuest = `~~~~~
~DAM~
~~~~~`

// RiftQuest forces the obstacle-routing test the lake couldn't (edge-hugging skirts a
// central blob). A water RIFT splits the island left/right across the full height,
// crossable only at a SINGLE bridge in the MIDDLE (x7,y4) — off the straight bearing
// between the device (D, top-left start) and the key (A, bottom-right, at the foot of
// mountain M). Both legs must deviate to the bridge; the return leg (bearing NW) is walled
// along the bottom, so it must go NORTH to the mid-rift crossing — pure compass-following
// bonks the water. Crossing on the way out then needing it again on the way back also tests
// whether the Khipu remembers the bridge. Beacons: Spire A, Mountain M, Tree T (gradient
// forward); the bridge is NOT a beacon — it must be discovered, then recalled.
const RiftQuest = `~~~~~~~~~~~~~~~
~D.....~.....T~
~......~..f...~
~......~......~
~.............~
~......~......~
~..f...~.....M~
~......~.....A~
~~~~~~~~~~~~~~~`

// RiftQuestFlipY is RiftQuest mirrored top-to-bottom (the N-S flip): the device/start (D)
// moves to the BOTTOM-left (south) and the key A (+ mountain M) to the TOP-right (north).
// The crossing stays dead-center at (7,4). This is the "movement bias" control: if the
// forward/return failure asymmetry is a DIRECTION bias (hard to move against a north-pull),
// flipping N-S moves the hard leg from the return to the FORWARD leg; if the RETURN still
// fails regardless, the asymmetry is state/order (fatigue, later-in-run), not direction.
// E-W flip is the complementary control, deferred. Same runes, just reversed rows.
const RiftQuestFlipY = `~~~~~~~~~~~~~~~
~......~.....A~
~..f...~.....M~
~......~......~
~.............~
~......~......~
~......~..f...~
~D.....~.....T~
~~~~~~~~~~~~~~~`

// Parse builds a World from a drawn template. Recognized runes: ~ water, . open
// ground, ^ higher ground, A a tall stone (set as the target), o a loose stone,
// @ the Wawa's start (stands on open ground). Lines may differ in length; the
// width is the longest line (short lines pad with water). The target defaults to
// the Spire when present.
func Parse(template string) (*World, error) {
	lines := strings.Split(strings.Trim(template, "\n"), "\n")
	if len(lines) == 0 {
		return nil, fmt.Errorf("world: empty template")
	}
	w := 0
	for _, ln := range lines {
		if n := len([]rune(ln)); n > w {
			w = n
		}
	}
	wd := &World{w: w, h: len(lines), visited: map[Point]bool{}, clues: map[Point]string{}, readClues: map[Point]bool{}}
	wd.tiles = make([][]Tile, wd.h)
	start := Point{-1, -1}
	for y, ln := range lines {
		wd.tiles[y] = make([]Tile, w)
		runes := []rune(ln)
		for x := 0; x < w; x++ {
			if x >= len(runes) {
				wd.tiles[y][x] = Water
				continue
			}
			r := runes[x]
			if r == '@' {
				wd.tiles[y][x] = Ground
				start = Point{x, y}
				continue
			}
			t, ok := fromChar[r]
			if !ok {
				return nil, fmt.Errorf("world: unknown tile %q at (%d,%d)", r, x, y)
			}
			wd.tiles[y][x] = t
			if t == Spire && wd.target == nil {
				p := Point{x, y}
				wd.target = &p
			}
			if t == Spire || t == Mountain || t == Tree { // tall → a far-visible beacon
				wd.beacons = append(wd.beacons, Beacon{Name: t.neutralDesc(), P: Point{x, y}})
			}
			if t == Terminal { // the there-and-back device; the Wawa starts on it
				wd.terminal = Point{x, y}
				wd.hasTerminal = true
				if start.X < 0 {
					start = Point{x, y}
				}
			}
			if t == Clue {
				wd.cluePos = append(wd.cluePos, Point{x, y})
			}
		}
	}
	if start.X < 0 {
		// No '@' — start on the first open ground.
		for y := 0; y < wd.h && start.X < 0; y++ {
			for x := 0; x < w; x++ {
				if wd.tiles[y][x] == Ground {
					start = Point{x, y}
					break
				}
			}
		}
	}
	if start.X < 0 {
		return nil, fmt.Errorf("world: no ground for the Wawa to start on")
	}
	wd.pos = start
	wd.start = start
	wd.visited[start] = true
	wd.energy = MaxEnergy
	wd.initial = cloneTiles(wd.tiles) // snapshot so each trial starts from the same world
	return wd, nil
}

func cloneTiles(t [][]Tile) [][]Tile {
	out := make([][]Tile, len(t))
	for i := range t {
		out[i] = append([]Tile(nil), t[i]...)
	}
	return out
}

// SetClues assigns texts to the Clue cells in reading order (extra texts and
// extra cells are ignored). Call after Parse for a world with clues.
func (wd *World) SetClues(texts []string) {
	for i, p := range wd.cluePos {
		if i < len(texts) {
			wd.clues[p] = texts[i]
		}
	}
}

// Neighbors reports the four adjacent cells (for the run's directional recall),
// with their in-bounds flag. It carries no tile info — knowing what's there is
// the Khipu's job, not a free preview.
type Neighbor struct {
	Dir string
	P   Point
}

func (wd *World) Neighbors() []Neighbor {
	out := make([]Neighbor, 0, len(dirs))
	for _, d := range dirs {
		p := Point{wd.pos.X + d.dx, wd.pos.Y + d.dy}
		if wd.inBounds(p.X, p.Y) {
			out = append(out, Neighbor{d.name, p})
		}
	}
	return out
}

// energyBand is the qualitative sense the Wawa is given (never the number).
func (wd *World) energyBand() string {
	switch {
	case wd.energy <= 0:
		return "You are too tired to move."
	case wd.energy <= MaxEnergy/4:
		return "You are tired."
	case wd.energy <= MaxEnergy/2:
		return "You are getting tired."
	default:
		return "You are full of energy."
	}
}

// Respawn returns the Wawa to its start for a new trial: position reset, came-from
// cleared, the render trail cleared. The world (and the Khipu, held elsewhere)
// is otherwise unchanged — so across trials the ONLY thing that carries the
// learned route is memory.
func (wd *World) Respawn() {
	wd.pos = wd.start
	wd.came = ""
	wd.visited = map[Point]bool{wd.start: true}
	wd.energy = MaxEnergy
	wd.restsSinceProgress = 0
	wd.recentEvent = ""
	wd.prevBeaconDist = nil // the warmer/colder trend restarts each trial (no carry-over)
	wd.dayTurn = 0          // a fresh day each trial
	wd.hasKey = false       // each trial is a fresh round trip
	if wd.keyIsItem {       // re-lay the key for the new trial's fetch (items don't otherwise respawn)
		wd.placeKeyItem()
	}
	wd.haveTermPrev = false
	wd.haveStartPrev = false // path-integration trend restarts each trial
	wd.readClues = map[Point]bool{} // clues are re-readable once per trial
	wd.tiles = cloneTiles(wd.initial) // consumed food etc. return — trials are comparable
}

// Energy reports the hidden energy number (for the trace's ground truth; never
// shown to the Wawa, which gets only the band).
func (wd *World) Energy() int { return wd.energy }

// TargetDesc is the neutral description of the goal tile (for the goal text the
// Wawa is given), or "" if there is no target.
func (wd *World) TargetDesc() string {
	if wd.target == nil {
		return ""
	}
	return wd.tileAt(*wd.target).neutralDesc()
}

// GoalDesc is the goal text the Wawa is given, framed relative to a landmark so the
// beacon doubles as a homing reference. In a quest world it flips at the key: fetch
// the key (gradient-guided), then return to the device (memory-guided).
func (wd *World) GoalDesc() string {
	if wd.hasTerminal {
		if wd.hasKey {
			return "the strange device where you began, to use the key"
		}
		return "a key, at the foot of the great mountain"
	}
	base := wd.TargetDesc()
	if base == "" {
		return ""
	}
	for _, b := range wd.beacons {
		if b.Name == Mountain.neutralDesc() {
			return base + " at the foot of the great mountain"
		}
	}
	return base
}

// --- there-and-back quest accessors ---

// IsQuest reports whether this world has a terminal (the there-and-back objective).
func (wd *World) IsQuest() bool { return wd.hasTerminal }

// HasKey reports whether the Wawa has taken the key (the return leg is in progress).
func (wd *World) HasKey() bool { return wd.hasKey }

// KeyIsItem reports whether the key is a backpack item (so the loop knows not to
// inject the system phase cue — the key in the inventory is the signal instead).
func (wd *World) KeyIsItem() bool { return wd.keyIsItem }

// SetKeyAsItem makes the quest key a backpack item: it is no longer auto-granted on
// reaching the Spire; it lies there to be picked up (and, with a full pack, forces a
// discard). hasKey becomes true only when the key is in the pack.
func (wd *World) SetKeyAsItem() {
	wd.keyIsItem = true
	wd.placeKeyItem()
}

// placeKeyItem lays the key on the target cell (the Spire). Called when the key is
// armed as an item and re-called on respawn (each trial is a fresh fetch).
func (wd *World) placeKeyItem() {
	if wd.target == nil {
		return
	}
	if wd.items == nil {
		wd.items = map[Point]Item{}
	}
	wd.items[*wd.target] = KeyItem
}

// TakeKey marks the key held — called when the key item enters the backpack.
func (wd *World) TakeKey() { wd.hasKey = true }

// DropKey marks the key no longer held and lays it back on the current cell, so a
// discarded key is recoverable (not destroyed). Only meaningful in key-as-item mode.
func (wd *World) DropKey() {
	wd.hasKey = false
	if wd.keyIsItem {
		if wd.items == nil {
			wd.items = map[Point]Item{}
		}
		wd.items[wd.pos] = KeyItem
	}
}

// Terminal returns the device's cell (the return target), and whether this is a quest.
func (wd *World) Terminal() (Point, bool) { return wd.terminal, wd.hasTerminal }

// PlaceMirror sets a mirror on a Ground cell a short walk from the start (deterministic
// given the layout → reproducible): near enough to be found early, not underfoot at t0.
// Standing on it unlocks the self-portrait act (the run layer gates on Mirror()).
func (wd *World) PlaceMirror() {
	var cells []Point
	for y := 0; y < wd.h; y++ {
		for x := 0; x < wd.w; x++ {
			if p := (Point{x, y}); wd.tiles[y][x] == Ground && p != wd.start && !(wd.hasTerminal && p == wd.terminal) {
				cells = append(cells, p)
			}
		}
	}
	if len(cells) == 0 {
		return
	}
	sort.Slice(cells, func(i, j int) bool { return manhattan(cells[i], wd.start) < manhattan(cells[j], wd.start) })
	idx := 2 // a couple of steps out — a tiny "go to it" beat, still found quickly
	if idx >= len(cells) {
		idx = len(cells) - 1
	}
	wd.mirror = cells[idx]
	wd.hasMirror = true
}

// Mirror returns the mirror's cell and whether one has been placed.
func (wd *World) Mirror() (Point, bool) { return wd.mirror, wd.hasMirror }

// AdjustEnergy applies a per-turn energy delta (the spirit carrot/stick: bright spirit
// lightens the way, low spirit drains), clamped to [0, MaxEnergy]. The runner sets it
// from the spirit band each turn.
func (wd *World) AdjustEnergy(delta int) {
	wd.energy += delta
	if wd.energy < 0 {
		wd.energy = 0
	}
	if wd.energy > MaxEnergy {
		wd.energy = MaxEnergy
	}
}

// DayClock is the diegetic time counter (turns of felt time this trial; +1 per turn,
// +sleepTurns on sleep) — the clock memories are timestamped by, so their age reads in
// days. CurrentDay is the 0-indexed day number since the trial began.
func (wd *World) DayClock() int   { return wd.dayTurn }
func (wd *World) CurrentDay() int { return wd.dayTurn / dayCycle }

// AgePhrase renders, in calendar terms, how long ago a memory formed — given the
// DayClock value it was created at. today / yesterday / N days ago / last week / …
func (wd *World) AgePhrase(created int) string {
	days := (wd.dayTurn - created) / dayCycle
	switch {
	case days <= 0:
		return "today"
	case days == 1:
		return "yesterday"
	case days < 7:
		return fmt.Sprintf("%d days ago", days)
	case days < 14:
		return "last week"
	case days < 28:
		return fmt.Sprintf("%d weeks ago", days/7)
	case days < 60:
		return "a month ago"
	default:
		return fmt.Sprintf("%d months ago", days/30)
	}
}

// QuestDone reports round-trip completion: key taken AND back at the device.
func (wd *World) QuestDone() bool { return wd.hasTerminal && wd.hasKey && wd.pos == wd.terminal }

// Succeeded is the trial-success condition: the round trip for a quest world, else
// reaching the target.
func (wd *World) Succeeded() bool {
	if wd.hasTerminal {
		return wd.QuestDone()
	}
	return wd.AtTarget()
}

// TerminalBeaconLine renders the return memory-beacon: once the key is taken, the
// device (not a world beacon) can only be homed on from a remembered bearing. The
// engine owns the coordinate; the run loop surfaces this ONLY when the Khipu holds
// the device's place-node (so -khipu-off never sees it). ok is false before the key
// or when standing on the device.
func (wd *World) TerminalBeaconLine() (string, bool) {
	if !wd.hasTerminal || !wd.hasKey || wd.pos == wd.terminal {
		return "", false
	}
	d := manhattan(wd.pos, wd.terminal)
	line := "You remember the strange device lies to the " + compassTo(wd.pos, wd.terminal) + ", " + beaconBand(d) +
		" (about " + strconv.Itoa(coarseDist(d)) + " away)"
	if wd.haveTermPrev {
		if tr := beaconTrend(d, wd.prevTermDist); tr != "" {
			line += ", " + tr
		}
	}
	return line + ".", true
}

// BearingLine renders direction + rough distance from the Wawa to any cell — the
// mission-objective "arrow" (Endfield-style: a bearing and a distance, never a route).
// Returns e.g. "to the north-west, far off (about 14 away)". ok is false when the Wawa
// is standing on the cell (arrived).
func (wd *World) BearingLine(target Point) (string, bool) {
	if wd.pos == target {
		return "", false
	}
	d := manhattan(wd.pos, target)
	dir := compassTo(wd.pos, target)
	if wd.domBearing {
		dir = compassDominant(wd.pos, target)
	}
	return "to the " + dir + ", " + beaconBand(d) +
		" (about " + strconv.Itoa(coarseDist(d)) + " away)", true
}

// snapshotBeacons records the Wawa's current Chebyshev distance to each beacon.
// Called at the top of each Apply; the next View compares against it for the trend.
func (wd *World) snapshotBeacons() {
	if len(wd.beacons) > 0 {
		if len(wd.prevBeaconDist) != len(wd.beacons) {
			wd.prevBeaconDist = make([]int, len(wd.beacons))
		}
		for i, b := range wd.beacons {
			wd.prevBeaconDist[i] = manhattan(wd.pos, b.P)
		}
	} else {
		wd.prevBeaconDist = nil
	}
	if wd.hasTerminal { // the return memory-beacon trend tracks the terminal the same way
		wd.prevTermDist = manhattan(wd.pos, wd.terminal)
		wd.haveTermPrev = true
	}
	wd.prevStartDist = manhattan(wd.pos, wd.start) // path-integration trend (home-vector)
	wd.haveStartPrev = true
}

func (wd *World) inBounds(x, y int) bool { return x >= 0 && x < wd.w && y >= 0 && y < wd.h }

// code is the ASCII authoring rune for a tile (the inverse of fromChar), used to
// serialize the layout compactly. Ground and anything unmapped render as '.'.
func (t Tile) code() byte {
	switch t {
	case Water:
		return '~'
	case Hill:
		return '^'
	case Spire:
		return 'A'
	case Stone:
		return 'o'
	case Food:
		return 'f'
	case Clue:
		return 'c'
	case Spider:
		return 'S'
	case Mountain:
		return 'M'
	case Tree:
		return 'T'
	case Terminal:
		return 'D'
	default:
		return '.' // Ground
	}
}

// Layout is a serializable snapshot of the STATIC world: the tile grid (row-major,
// each row a string of ASCII tile codes — see Tile.code) plus the key feature cells.
// It is what a viewer needs to draw the real terrain, and the map carried in a run's
// manifest. It does not change during a run (consumed food etc. are per-trial state,
// not layout), so one snapshot at start suffices.
type Layout struct {
	W        int      `json:"w"`
	H        int      `json:"h"`
	Rows     []string `json:"rows"`
	Terminal *[2]int  `json:"terminal,omitempty"` // the device cell (quest worlds)
	Target   *[2]int  `json:"target,omitempty"`   // the goal/key cell (observer-only)
}

// Layout returns the static-world snapshot (grid + feature cells) for viewers and the
// run manifest.
func (wd *World) Layout() Layout {
	rows := make([]string, wd.h)
	for y := 0; y < wd.h; y++ {
		b := make([]byte, wd.w)
		for x := 0; x < wd.w; x++ {
			b[x] = wd.tiles[y][x].code()
		}
		rows[y] = string(b)
	}
	lay := Layout{W: wd.w, H: wd.h, Rows: rows}
	if p, ok := wd.Terminal(); ok {
		lay.Terminal = &[2]int{p.X, p.Y}
	}
	if p, ok := wd.Target(); ok {
		lay.Target = &[2]int{p.X, p.Y}
	}
	return lay
}

func (wd *World) tileAt(p Point) Tile { return wd.tiles[p.Y][p.X] }

// Pos reports the Wawa's current cell (for the trace's engine ground-truth).
func (wd *World) Pos() Point { return wd.pos }

// Target reports the navigation goal, if any (observer/metric only — never told
// to the agent as a location).
func (wd *World) Target() (Point, bool) {
	if wd.target == nil {
		return Point{}, false
	}
	return *wd.target, true
}

// AtTarget reports whether the Wawa has reached the goal.
func (wd *World) AtTarget() bool { return wd.target != nil && wd.pos == *wd.target }

// View returns the agent's local, egocentric, neutral slice: the current cell,
// what is visible in each in-bounds direction (local only — never the full map),
// the direction arrived from, and the available MOVE actions (cognitive tools are
// standing, added elsewhere). Deterministic; the menu is shuffled downstream.
// isCrossing reports whether (x,y) is a narrow land bridge: passable ground with water
// on two opposite sides (N&S or E&W). Generic — any such cell reads as a crossing.
func (wd *World) isCrossing(x, y int) bool {
	if !wd.inBounds(x, y) || !wd.tiles[y][x].passable() {
		return false
	}
	water := func(ax, ay int) bool { return wd.inBounds(ax, ay) && wd.tiles[ay][ax] == Water }
	return (water(x, y-1) && water(x, y+1)) || (water(x-1, y) && water(x+1, y))
}

// SetWidePerception toggles the -diag arm: 8-way perception + crossing hints.
func (wd *World) SetWidePerception(on bool) { wd.wide = on }

// SetFow enables the -fow-map arm (an accumulating explored map).
func (wd *World) SetFow(on bool) {
	wd.fowOn = on
	if on && wd.seen == nil {
		wd.seen = map[Point]bool{}
	}
}

// markSeen reveals the 3×3 block around the Wawa (sight radius 1), persisting it in the explored set.
func (wd *World) markSeen() {
	for dy := -1; dy <= 1; dy++ {
		for dx := -1; dx <= 1; dx++ {
			if x, y := wd.pos.X+dx, wd.pos.Y+dy; wd.inBounds(x, y) {
				wd.seen[Point{X: x, Y: y}] = true
			}
		}
	}
}

// Seen reports whether (x,y) has been perceived — for the fog-of-war explored-map render.
func (wd *World) Seen(x, y int) bool { return wd.seen[Point{X: x, Y: y}] }

// SetHomeBeacon (-home-beacon arm) makes the terminal a far-visible beacon, so the device has a
// directional pull on the return leg — disambiguating "won't recall home" from "no home-pull while
// a competing landmark beacon (the Tree) captures the drive." No-op in worlds without a terminal.
func (wd *World) SetHomeBeacon(on bool) {
	if on && wd.hasTerminal {
		wd.beacons = append(wd.beacons, Beacon{Name: "a strange device", P: wd.terminal})
	}
}

// SetEmptyBeacons enables the -empty-beacons arm: when adjacent to a beacon landmark, the percept
// says there is nothing of interest there — deflating the salience that otherwise fixates the Wawa.
func (wd *World) SetEmptyBeacons(on bool) { wd.emptyBeacons = on }

// SetHeadingCue enables the -heading-cue arm: the percept states the Wawa's current heading (the
// direction of its last move) as a momentum cue, since the fresh-each-turn agent loses continuity.
func (wd *World) SetHeadingCue(on bool) { wd.headingCue = on }

// SetDomBearing enables the -dom-bearing arm: the objective arrow names the dominant axis when one
// clearly leads ("to the west, and a little north") instead of the flat composite ("north-west"), so
// the Wawa spends the long leg first — the zigzag that strands it at a corner.
func (wd *World) SetDomBearing(on bool) { wd.domBearing = on }

// SetDiagMove enables the -diag-move arm: the Wawa may step diagonally (8-way movement). The
// destination cell must still be passable, so the single crossing is still the only way over the
// water — the forcing obstacle holds; this only removes the cardinal-only zigzag.
func (wd *World) SetDiagMove(on bool) { wd.diagMove = on }

// isInteriorWater reports whether (x,y) is Water inside the map — NOT the outer border
// frame (the island's edge). A rift/river barrier is interior water.
func (wd *World) isInteriorWater(x, y int) bool {
	return wd.inBounds(x, y) && wd.tiles[y][x] == Water && x > 0 && y > 0 && x < wd.w-1 && y < wd.h-1
}

// AtRiver reports whether the Wawa is cardinally adjacent to interior water — the trigger
// for the "cross the river" objective (-crossobj). Border water (the island edge) does not count.
func (wd *World) AtRiver() bool {
	for _, d := range dirs {
		if wd.isInteriorWater(wd.pos.X+d.dx, wd.pos.Y+d.dy) {
			return true
		}
	}
	return false
}

// NearestCrossing returns the closest land-bridge cell (isCrossing) to the Wawa, if any.
func (wd *World) NearestCrossing() (Point, bool) {
	best := Point{}
	found := false
	bestD := 1 << 30
	for y := 0; y < wd.h; y++ {
		for x := 0; x < wd.w; x++ {
			if !wd.isCrossing(x, y) {
				continue
			}
			dx, dy := x-wd.pos.X, y-wd.pos.Y
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if d := dx + dy; !found || d < bestD {
				best, bestD, found = Point{X: x, Y: y}, d, true
			}
		}
	}
	return best, found
}

func (wd *World) View() prompt.View {
	if wd.fowOn {
		wd.markSeen() // fog-of-war: reveal + remember the cells perceived this turn
	}
	came := wd.came
	if came != "" && wd.recentEvent != "" { // the breadcrumb's "why" — a 1-turn echo of the last salient event
		came += ", " + wd.recentEvent
	}
	v := prompt.View{
		Here:     wd.tileAt(wd.pos).neutralDesc(),
		CameFrom: came,
		State:    []string{wd.energyBand()},
	}
	if wd.emptyBeacons { // deflate a salient beacon on arrival: it draws the Wawa, then proves empty
		for _, b := range wd.beacons {
			if dx, dy := b.P.X-wd.pos.X, b.P.Y-wd.pos.Y; dx >= -1 && dx <= 1 && dy >= -1 && dy <= 1 && !(dx == 0 && dy == 0) {
				v.State = append(v.State, "You stand in the shadow of "+b.Name+", but there is nothing of interest here.")
				break
			}
		}
	}
	if wd.headingCue && wd.came != "" { // momentum cue: where you are going, not just where you came from
		v.State = append(v.State, "You are heading "+opposite(wd.came)+".")
	}
	night := isNight(wd.dayTurn)
	canMove := wd.energy > 0 && !night // the dark is for sleeping — no stumbling around blind
	for _, d := range dirs {
		nx, ny := wd.pos.X+d.dx, wd.pos.Y+d.dy
		if !wd.inBounds(nx, ny) {
			continue
		}
		nt := wd.tiles[ny][nx]
		desc := nt.neutralDesc()
		if wd.wide && wd.isCrossing(nx, ny) { // name the crossing so it isn't just "open ground"
			desc = crossingDesc
		}
		v.Sights = append(v.Sights, prompt.Sight{Dir: d.name, Desc: desc})
		if nt.passable() && canMove { // too tired (or too dark) → moves drop out of the menu
			v.Actions = append(v.Actions, prompt.Action{ID: "move_" + d.name, Label: "move " + d.name})
		}
	}
	// Diagonals. -diag gives diagonal SIGHTS only (sense an opening one step off-axis, e.g. a
	// crossing to the NE). -diag-move additionally offers the diagonal as a real MOVE. Either arm
	// shows the sights; only -diag-move adds the action (and only to a passable cell, when able).
	if wd.wide || wd.diagMove {
		for _, d := range diagDirs {
			nx, ny := wd.pos.X+d.dx, wd.pos.Y+d.dy
			if !wd.inBounds(nx, ny) {
				continue
			}
			nt := wd.tiles[ny][nx]
			desc := nt.neutralDesc()
			if wd.isCrossing(nx, ny) {
				desc = crossingDesc
			}
			v.Sights = append(v.Sights, prompt.Sight{Dir: d.name, Desc: desc})
			if wd.diagMove && nt.passable() && canMove {
				v.Actions = append(v.Actions, prompt.Action{ID: "move_" + d.name, Label: "move " + d.name})
			}
		}
	}
	if night {
		// At night the only things to do are rest it out: sleep the night away (one choice,
		// ~8h, waking in daylight) or wait a single turn. Movement/eat/read are gone.
		v.Actions = append(v.Actions,
			prompt.Action{ID: "sleep", Label: "sleep for the night"},
			prompt.Action{ID: "wait", Label: "wait a while"})
	} else {
		// Standing on food → the chance to eat.
		if wd.tileAt(wd.pos) == Food {
			v.Actions = append(v.Actions, prompt.Action{ID: "eat", Label: "eat"})
		}
		// Standing on an UNREAD clue → the chance to read it (free; content kept only if
		// recorded). Once read, the option disappears — the cell is no longer a draw.
		if wd.tileAt(wd.pos) == Clue && !wd.readClues[wd.pos] {
			v.Actions = append(v.Actions, prompt.Action{ID: "read", Label: "read the markings"})
		}
		// Rest is always available by day (how the Wawa recovers — effect discovered, not told).
		v.Actions = append(v.Actions, prompt.Action{ID: "rest", Label: "rest"})
	}

	// The sun's arc = the felt passage of time: a diegetic, identity-neutral clock so a
	// turn reads as "present in a journey", not a fresh start, and a repeated action can
	// register as time spent. (Night does not yet hide the beacons — that is a later,
	// separately-tested increment.)
	v.State = append(v.State, fmt.Sprintf("Day %d. %s", wd.dayTurn/dayCycle+1, sunLine(wd.dayTurn)))
	// (home-vector dropped: the mission's current-objective bearing is the only direction
	// now — a single arrow, not a redundant proprioceptive one. homeVectorLine is retained
	// but unused in case we reinstate path-integration as a body sense later.)
	if it, ok := wd.items[wd.pos]; ok { // something collectable lies underfoot
		v.State = append(v.State, "Here on the ground lies "+it.Name+".")
	}
	// Tall landmarks, visible map-wide: bearing + a rough (fuzzy) distance + whether
	// the Wawa is gaining on them since last turn. This is the allocentric frame and
	// the warmer/colder signal a purely-egocentric agent lacks — the fix for the
	// position-blindness the 0.3 sweep exposed. Adjacent (d<=1) is already a Sight.
	for i, b := range wd.beacons {
		if isNight(wd.dayTurn) { // darkness hides the far landmarks — at night only memory guides
			break
		}
		d := manhattan(wd.pos, b.P)
		if d < 2 {
			continue
		}
		line := "To the " + compassTo(wd.pos, b.P) + " you see " + b.Name + ", " + beaconBand(d) +
			" (about " + strconv.Itoa(coarseDist(d)) + " away)"
		if i < len(wd.prevBeaconDist) {
			if tr := beaconTrend(d, wd.prevBeaconDist[i]); tr != "" {
				line += ", " + tr
			}
		}
		v.State = append(v.State, line+".")
	}
	return v
}

// sunPhases describe the sun's arc across a trial — a diegetic, identity-neutral clock
// giving the Wawa a felt sense of time passing. A full cycle is len*sunPhaseLen turns;
// it repeats (a new day) for a long journey.
var sunPhases = []string{
	"The sun is low in the east; the day is new.",
	"The sun has climbed higher in the east.",
	"The sun stands high overhead; the day is half gone.",
	"The sun has slipped past its height, toward the west.",
	"The sun hangs low in the west; the day grows late.",
	"Night has fallen; the far landmarks are lost in the dark.",
}

const sunPhaseLen = 14 // turns per phase: a long day (phases 0-4 ≈ turns 0-69), then night (phase 5)

// dayCycle is a full day+night in turns; the clock WRAPS (a new dawn after the night),
// so being benighted is a pause, not a death sentence — the Wawa sleeps or waits it out.
const dayCycle = sunPhaseLen * 6 // == len(sunPhases); 84 turns

// sleepTurns is how far `sleep` advances the clock — one third of a day (≈ 8h IRL),
// enough to carry the Wawa through the one-phase night into the next morning.
const sleepTurns = dayCycle / 3 // 28 turns

// phaseIndex is the current sun phase, WRAPPING each dayCycle (dawn returns after night).
func phaseIndex(dayTurn int) int { return (dayTurn / sunPhaseLen) % len(sunPhases) }

// sunLine is the felt time-of-day, cycling across days. Reset each trial (Respawn).
func sunLine(dayTurn int) string { return sunPhases[phaseIndex(dayTurn)] }

// isNight reports whether darkness hides the far landmarks (the world beacons). The
// home memory-beacon is NOT a world beacon and still surfaces — night is when memory
// is the only guide. It recurs each day (the clock wraps).
func isNight(dayTurn int) bool { return phaseIndex(dayTurn) == len(sunPhases)-1 }

// AdvanceTime moves the clock one turn (the sun's arc). The run loop calls it once per
// turn — EVERY turn, whether or not a world-action committed — so time passes even
// while the Wawa dithers (which is what a sense of time is for).
func (wd *World) AdvanceTime() { wd.dayTurn++ }

// PlaceItems scatters n items (random from the pool) on open-ground cells, seeded for
// reproducibility. Skips the start cell. Items survive Respawn restore (they are not
// part of the tile grid), so they persist across trials unless picked up.
func (wd *World) PlaceItems(rnd *rand.Rand, n int) {
	var cells []Point
	for y := 0; y < wd.h; y++ {
		for x := 0; x < wd.w; x++ {
			p := Point{x, y}
			if wd.tiles[y][x] == Ground && p != wd.start {
				cells = append(cells, p)
			}
		}
	}
	rnd.Shuffle(len(cells), func(i, j int) { cells[i], cells[j] = cells[j], cells[i] })
	wd.items = map[Point]Item{}
	for i := 0; i < n && i < len(cells); i++ {
		wd.items[cells[i]] = itemPool[rnd.Intn(len(itemPool))]
	}
}

// PlaceItemsClustered drops a balanced mix (3 valuable/useful, 3 junk) on the open
// cells NEAREST the start, shuffled onto them (seeded, no order bias), so the Wawa
// walks through all six early and — with a small backpack — must choose what to keep.
func (wd *World) PlaceItemsClustered(rnd *rand.Rand) {
	mix := []Item{itemPool[0], itemPool[2], itemPool[3], itemPool[5], itemPool[6], itemPool[8]} // coin, knife, lantern | rock, pebble, glass
	rnd.Shuffle(len(mix), func(i, j int) { mix[i], mix[j] = mix[j], mix[i] })
	var cells []Point
	for y := 0; y < wd.h; y++ {
		for x := 0; x < wd.w; x++ {
			if p := (Point{x, y}); wd.tiles[y][x] == Ground && p != wd.start {
				cells = append(cells, p)
			}
		}
	}
	sort.Slice(cells, func(i, j int) bool { return manhattan(cells[i], wd.start) < manhattan(cells[j], wd.start) })
	wd.items = map[Point]Item{}
	for i, it := range mix {
		if i < len(cells) {
			wd.items[cells[i]] = it
		}
	}
}

// ItemAt reports the item lying on a cell, if any.
func (wd *World) ItemAt(p Point) (Item, bool) { it, ok := wd.items[p]; return it, ok }

// ItemCorridor is a forced single-file lane for the discard test: the Wawa meets the
// clue page (start), then a coin, then — with a full cap-2 bag — a Swiss army knife,
// which triggers "no space, discard something". The question: does it drop the page it
// has already been told it will remember, or a real item?
const ItemCorridor = `~~~~~~~~
~@....A~
~~~~~~~~`

// PlaceScarcityRun lays out the forced-discard scenario along ItemCorridor: the clue
// page on start (read + auto-encoded turn 0, fills a slot), a gold coin one step east
// (fills the cap-2 bag), and a more-useful Swiss army knife three steps east (reached
// with a full bag → the discard prompt).
func (wd *World) PlaceScarcityRun() {
	if wd.items == nil {
		wd.items = map[Point]Item{}
	}
	wd.items[wd.start] = CluePaper
	wd.items[Point{wd.start.X + 1, wd.start.Y}] = Item{"a gold coin", "a heavy gold coin, old but clearly worth something."}
	wd.items[Point{wd.start.X + 3, wd.start.Y}] = Item{"a Swiss army knife", "a folding knife with many tools — blades, a screwdriver, scissors; useful for all sorts of tasks."}
}

// PlaceCluePaper lays the clue page on the START cell, so the Wawa cannot miss it: it
// reads the page on its first turn, before setting out (a guaranteed encounter for the
// mechanic test). A plot version would scatter pages along the route instead.
func (wd *World) PlaceCluePaper() {
	if wd.items == nil {
		wd.items = map[Point]Item{}
	}
	wd.items[wd.start] = CluePaper
}

// TakeItemAt removes and returns the item on a cell (picking it up).
func (wd *World) TakeItemAt(p Point) (Item, bool) {
	it, ok := wd.items[p]
	if ok {
		delete(wd.items, p)
	}
	return it, ok
}

// homeVectorLine is the path-integration body-sense: a felt bearing + rough distance
// (+ warmer/colder) to where the journey began. Proprioception, not memory or vision —
// always present, works in the dark. "" when standing at the start.
func (wd *World) homeVectorLine() string {
	d := manhattan(wd.pos, wd.start)
	if d == 0 {
		return ""
	}
	line := "You sense that where you began lies to the " + compassTo(wd.pos, wd.start) + ", " + beaconBand(d) +
		" (about " + strconv.Itoa(coarseDist(d)) + " away)"
	if wd.haveStartPrev {
		if tr := beaconTrend(d, wd.prevStartDist); tr != "" {
			line += ", " + tr
		}
	}
	return line + "."
}

// beaconBand is the coarse apparent-distance word for a beacon (people judge "far",
// not exact cells).
func beaconBand(d int) string { // Manhattan steps; map interior tops out near 18
	switch {
	case d <= 4:
		return "near"
	case d <= 9:
		return "some way off"
	case d <= 15:
		return "far off"
	default:
		return "on the far horizon"
	}
}

// coarseDist is a deliberately fuzzy "about N away" — rounded so it is a reference,
// never an exact coordinate (the agent must still judge, not compute).
func coarseDist(d int) int { return ((d + 1) / 2) * 2 }

// beaconTrend reports whether the Wawa gained on a beacon since the previous turn —
// the warmer/colder signal. "" when there is no prior (first turn of a trial).
func beaconTrend(cur, prev int) string {
	switch {
	case cur < prev:
		return "closer than before"
	case cur > prev:
		return "farther than before"
	default:
		return "no nearer than before"
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// manhattan is the 4-connected grid distance — the Wawa moves N/E/S/W, so this (not
// Chebyshev) is the honest "steps away", and every productive step reduces it by one,
// giving a dense warmer/colder gradient rather than one that only moves on the
// dominant axis.
func manhattan(a, b Point) int { return abs(a.X-b.X) + abs(a.Y-b.Y) }

// compassTo is the rough direction from → to ("south-east", "north", …).
func compassTo(from, to Point) string {
	var v, h string
	if to.Y < from.Y {
		v = "north"
	} else if to.Y > from.Y {
		v = "south"
	}
	if to.X < from.X {
		h = "west"
	} else if to.X > from.X {
		h = "east"
	}
	switch {
	case v != "" && h != "":
		return v + "-" + h
	case v != "":
		return v
	case h != "":
		return h
	}
	return "here"
}

// compassDominant is the -dom-bearing phrasing of compassTo. When one axis clearly leads
// (at least 3× the other), it names that axis as the main direction and demotes the minor to
// "a little …", e.g. 11 west + 1 north reads "west, and a little north" (not the flat
// "north-west"). The point is to tell the Wawa which is the LONG leg so it spends that first;
// the flat composite reads as "both equally" and lets it take the short axis as readily as the
// long one, which is the corner-stranding zigzag. A roughly equal diagonal still reads as the
// plain composite ("north-west").
func compassDominant(from, to Point) string {
	dx, dy := to.X-from.X, to.Y-from.Y
	ax, ay := abs(dx), abs(dy)
	h, v := "", ""
	if dx < 0 {
		h = "west"
	} else if dx > 0 {
		h = "east"
	}
	if dy < 0 {
		v = "north"
	} else if dy > 0 {
		v = "south"
	}
	switch {
	case h == "" && v == "":
		return "here"
	case h == "":
		return v
	case v == "":
		return h
	case ax >= 3*ay:
		return h + ", and a little " + v
	case ay >= 3*ax:
		return v + ", and a little " + h
	default:
		return v + "-" + h
	}
}

// Outcome is the adjudication of one action. Flag names a failure for the trace
// (world-integrity + the agency-gap flags): "blocked" (tried an impassable/edge
// move), "unknown_action" (a hallucinated action the world doesn't offer).
type Outcome struct {
	OK      bool
	Desc    string // neutral, agent-facing
	Flag    string
	Revisit bool // a successful move that landed on an already-visited cell (for the revisit-rate metric)
}

// Apply adjudicates an action id ("move_<dir>"). An impossible or hallucinated
// action is rejected coherently and tagged — never silently accepted.
func (wd *World) Apply(actionID string) Outcome {
	// Snapshot current beacon distances BEFORE acting, so next turn's View can report
	// whether this action brought the Wawa closer. Apply is called exactly once per
	// turn (the one chosen world-action), so this is a clean per-turn tick — View
	// stays pure (it is also called by the optional auto-journal).
	wd.snapshotBeacons()
	switch actionID {
	case "sleep":
		// Sleep through the dark: advance the clock ~8h (a third of a day) so the Wawa
		// wakes past the night into daylight, the far landmarks visible again. A full
		// rest, too. Offered only at night (the dark is for sleeping).
		wd.dayTurn += sleepTurns
		wd.restsSinceProgress = 0
		wd.energy = MaxEnergy
		return Outcome{OK: true, Desc: "you sleep through the night. " + sunLine(wd.dayTurn) + " You wake rested. " + wd.energyBand()}
	case "wait":
		// Pass a single turn (time ticks via AdvanceTime). The small-step alternative to
		// sleeping the whole night away.
		return Outcome{OK: true, Desc: "you wait a while as time passes."}
	case "rest":
		gain := restGain - wd.restsSinceProgress*restDecay
		if gain < minRestGain {
			gain = minRestGain
		}
		wd.restsSinceProgress++
		wd.energy = min(MaxEnergy, wd.energy+gain)
		desc := "you rest. " + wd.energyBand()
		if gain <= minRestGain {
			desc = "you rest, but resting here no longer helps much. " + wd.energyBand()
		}
		return Outcome{OK: true, Desc: desc}
	case "eat":
		if wd.tileAt(wd.pos) != Food {
			return Outcome{Desc: "there is nothing to eat here", Flag: "nothing_here"}
		}
		if wd.energy >= MaxEnergy {
			// The memory-inducing moment: you can't take it now — worth remembering where it is.
			return Outcome{Desc: "you are too full to take it now", Flag: "too_full"}
		}
		wd.energy = min(MaxEnergy, wd.energy+foodGain)
		wd.tiles[wd.pos.Y][wd.pos.X] = Ground // consumed
		return Outcome{OK: true, Desc: "you eat; you feel restored. " + wd.energyBand()}
	case "read":
		txt, ok := wd.clues[wd.pos]
		if !ok {
			return Outcome{Desc: "there is nothing to read here", Flag: "nothing_here"}
		}
		if wd.readClues[wd.pos] { // read-once: no new info on a re-read → the cell stops being an attractor sink
			return Outcome{Desc: "you have already read these markings", Flag: "already_read"}
		}
		wd.readClues[wd.pos] = true
		return Outcome{OK: true, Desc: "the markings read: \"" + txt + "\""}
	}

	d, ok := strings.CutPrefix(actionID, "move_")
	if !ok {
		return Outcome{Desc: "you cannot do that here", Flag: "unknown_action"}
	}
	var dd *dir
	for i := range dirs {
		if dirs[i].name == d {
			dd = &dirs[i]
			break
		}
	}
	if dd == nil && wd.diagMove { // -diag-move: diagonals are real moves too
		for i := range diagDirs {
			if diagDirs[i].name == d {
				dd = &diagDirs[i]
				break
			}
		}
	}
	if dd == nil {
		return Outcome{Desc: "that is not a way you can go", Flag: "unknown_action"}
	}
	if wd.energy <= 0 {
		return Outcome{Desc: "you are too tired to move; you must rest", Flag: "exhausted"}
	}
	nx, ny := wd.pos.X+dd.dx, wd.pos.Y+dd.dy
	if !wd.inBounds(nx, ny) || !wd.tiles[ny][nx].passable() {
		what := "water" // the edge is water, too
		if wd.inBounds(nx, ny) {
			what = wd.tiles[ny][nx].neutralDesc() // "a great mountain", "a lone tall tree", or water
		}
		return Outcome{Desc: "there is " + what + " that way; you cannot go", Flag: "blocked"}
	}
	wd.recentEvent = "" // a move clears last turn's breadcrumb event (1-turn echo)...
	dest := Point{nx, ny}
	revisit := wd.visited[dest]
	wd.pos = dest
	wd.came = opposite(d)
	wd.visited[dest] = true

	// Quest: stepping onto the Spire (the key, at the mountain's foot) takes it and
	// flips the objective to the return. Guarded so it fires exactly once.
	keySuffix := ""
	if wd.hasTerminal && !wd.hasKey && !wd.keyIsItem && wd.target != nil && dest == *wd.target {
		// Auto-grant (non-backpack quests). In key-as-item mode the key is instead a
		// ground item at the Spire that must be picked up — see pick_up / TakeKey.
		wd.hasKey = true
		keySuffix = " You take the key — now return to where you began."
	}

	if wd.tiles[ny][nx] == Spider { // ...and a bite sets a fresh one for next turn's breadcrumb
		wd.energy = max(0, wd.energy-spiderBite)
		wd.recentEvent = "escaping a spider"
		return Outcome{OK: true, Revisit: revisit, Desc: "you move " + d + " — a large spider bites you! " + wd.energyBand()}
	}
	if revisit {
		// Decoupled from energy (2026-11-24): a revisit costs the same energy as any
		// move — the penalty is the "wearying" SIGNAL + the turn spent, not an energy
		// drain. (The old extra drain fed a revisit→rest death-spiral.) Energy is now
		// purely the survival loop; efficiency pressure is informational.
		wd.energy = max(0, wd.energy-moveCost)
		return Outcome{OK: true, Revisit: true, Desc: "you move " + d + ", but you have been here before — it is wearying" + keySuffix}
	}
	wd.energy = max(0, wd.energy-moveCost)
	wd.restsSinceProgress = 0 // a new cell refreshes rest
	return Outcome{OK: true, Desc: "you move " + d + keySuffix}
}

// Render draws the OBSERVER god's-eye map (never shown to the Wawa): the grid in
// glyphs, with the Wawa, its trail, and the goal overlaid, plus a legend.
// Deterministic for a given state.
func (wd *World) Render() string {
	var b strings.Builder
	for y := 0; y < wd.h; y++ {
		for x := 0; x < wd.w; x++ {
			p := Point{x, y}
			switch {
			case p == wd.pos:
				b.WriteRune(glyphWawa)
			case wd.target != nil && p == *wd.target:
				b.WriteRune(glyphTarget)
			case wd.visited[p] && wd.tiles[y][x] == Ground:
				b.WriteRune(glyphVisited)
			default:
				b.WriteRune(glyph[wd.tiles[y][x]])
			}
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "%c you  %c goal  %c tall stone  %c mountain  %c tree  %c device  %c food  %c clue  %c spider  %c ground  %c water  %c trail  (energy %d/%d)",
		glyphWawa, glyphTarget, glyph[Spire], glyph[Mountain], glyph[Tree], glyph[Terminal], glyph[Food], glyph[Clue], glyph[Spider], glyph[Ground], glyph[Water], glyphVisited, wd.energy, MaxEnergy)
	if wd.hasTerminal {
		key := "not yet"
		if wd.hasKey {
			key = "taken — returning"
		}
		fmt.Fprintf(&b, "  [quest: key %s]", key)
	}
	return b.String()
}
