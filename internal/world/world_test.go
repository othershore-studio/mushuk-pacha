// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package world_test

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"

	"github.com/othershore-studio/mushuk-pacha/internal/prompt"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

func island(t *testing.T) *world.World {
	t.Helper()
	w, err := world.Parse(world.DefaultIsland)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return w
}

func TestParse_Island(t *testing.T) {
	w := island(t)
	if got := w.Pos(); got != (world.Point{X: 1, Y: 1}) {
		t.Errorf("start = %+v, want {1,1}", got)
	}
	tgt, ok := w.Target()
	if !ok || tgt != (world.Point{X: 4, Y: 3}) {
		t.Errorf("target = %+v,%v, want {4,3},true", tgt, ok)
	}
}

func TestParse_UnknownTile(t *testing.T) {
	if _, err := world.Parse("~#~"); err == nil {
		t.Fatal("want error on unknown tile rune")
	}
}

// The View is local, neutral, and correct: from the start the Wawa sees four
// neighbors (water N/W, ground E/S) but can only MOVE onto the two passable ones.
func TestView_LocalNeutralAdjacency(t *testing.T) {
	v := island(t).View()
	if v.Here != "open ground" {
		t.Errorf("Here = %q, want %q", v.Here, "open ground")
	}
	if v.CameFrom != "" {
		t.Errorf("CameFrom = %q, want empty on the first turn", v.CameFrom)
	}
	if len(v.Sights) != 4 {
		t.Errorf("want 4 sights (one per in-bounds neighbor), got %d: %+v", len(v.Sights), v.Sights)
	}
	acts := map[string]bool{}
	for _, a := range v.Actions {
		acts[a.ID] = true
	}
	if !acts["move_east"] || !acts["move_south"] {
		t.Errorf("want move east+south available, got %+v", v.Actions)
	}
	if acts["move_north"] || acts["move_west"] {
		t.Errorf("water neighbors must not be movable, got %+v", v.Actions)
	}
}

func TestApply_Move(t *testing.T) {
	w := island(t)
	out := w.Apply("move_east")
	if !out.OK || w.Pos() != (world.Point{X: 2, Y: 1}) {
		t.Fatalf("move_east: out=%+v pos=%+v", out, w.Pos())
	}
	if v := w.View(); v.CameFrom != "west" {
		t.Errorf("after moving east, CameFrom = %q, want west", v.CameFrom)
	}
}

func TestApply_Blocked(t *testing.T) {
	w := island(t)
	before := w.Pos()
	out := w.Apply("move_north") // water
	if out.OK || out.Flag != "blocked" || w.Pos() != before {
		t.Fatalf("move into water: out=%+v pos=%+v (want blocked, unchanged)", out, w.Pos())
	}
}

// A hallucinated action is rejected coherently and tagged — world-integrity +
// the agency-gap flags.
func TestApply_Hallucinated(t *testing.T) {
	w := island(t)
	for _, id := range []string{"fly", "move_up", "teleport_to_castle"} {
		out := w.Apply(id)
		if out.OK || out.Flag != "unknown_action" {
			t.Errorf("Apply(%q) = %+v, want !OK + unknown_action", id, out)
		}
	}
}

func TestAtTarget(t *testing.T) {
	w := island(t)
	for _, step := range []string{"move_east", "move_east", "move_east", "move_south", "move_south"} {
		if out := w.Apply(step); !out.OK {
			t.Fatalf("step %s failed: %+v (pos %+v)", step, out, w.Pos())
		}
	}
	if !w.AtTarget() {
		t.Fatalf("expected to reach the target at %+v, got %+v", mustTarget(t, w), w.Pos())
	}
}

func mustTarget(t *testing.T, w *world.World) world.Point {
	t.Helper()
	p, _ := w.Target()
	return p
}

// The world feeds the prompt assembler cleanly: View() satisfies the contract and
// produces a usable turn prompt.
func TestView_IntoAssembler(t *testing.T) {
	out := prompt.Assemble(island(t).View(), rand.New(rand.NewSource(1)))
	if !strings.Contains(out, "move east") || !strings.Contains(out, "move south") {
		t.Errorf("assembled prompt missing expected actions:\n%s", out)
	}
	if !strings.Contains(out, "Where you are: open ground") {
		t.Errorf("assembled prompt missing the current place:\n%s", out)
	}
}

// Render is observer-only: it shows the Wawa, the goal, and a legend. Deterministic.
func TestRender_Observer(t *testing.T) {
	w := island(t)
	r1 := w.Render()
	r2 := w.Render()
	if r1 != r2 {
		t.Error("Render is not deterministic for a fixed state")
	}
	if !strings.ContainsRune(r1, '◉') {
		t.Error("render must show the Wawa (◉)")
	}
	if !strings.ContainsRune(r1, '◇') {
		t.Error("render must show the goal (◇)")
	}
	if !strings.Contains(r1, "you") || !strings.Contains(r1, "goal") {
		t.Error("render must include a legend")
	}
}

// The agent-facing tile descriptions must be identity- and culture-neutral: no
// gendered tokens, no culture/biome words (the neutrality pillar reaches the
// world's prose too, since it flows into the prompt).
// Moving drains energy; at zero the Wawa is exhausted (moves blocked, only rest
// in the menu); rest recovers it.
func TestEnergy_DepleteAndRest(t *testing.T) {
	w, err := world.Parse("~~~~\n~@.~\n~~~~") // a 2-cell corridor to oscillate in
	if err != nil {
		t.Fatal(err)
	}
	// Drain by oscillating (revisits drain faster) until a move is blocked.
	blocked := false
	for i := 0; i < 200 && !blocked; i++ {
		dir := "move_east"
		if i%2 == 1 {
			dir = "move_west"
		}
		if o := w.Apply(dir); !o.OK {
			blocked = true
		}
	}
	if !blocked || w.Energy() != 0 {
		t.Fatalf("oscillating should exhaust the Wawa to 0 and block a move (energy %d)", w.Energy())
	}
	if o := w.Apply("move_east"); o.OK || o.Flag != "exhausted" {
		t.Errorf("exhausted move should be blocked: %+v", o)
	}
	// The menu drops moves, keeps rest; the band says too tired.
	v := w.View()
	if hasAction(v, "move_east") {
		t.Error("exhausted: moves must drop from the menu")
	}
	if !hasAction(v, "rest") {
		t.Error("rest must remain available when exhausted")
	}
	if v.State[0] != "You are too tired to move." {
		t.Errorf("band = %q, want too-tired", v.State[0])
	}
	// Rest recovers → no longer exhausted (any move failure is now terrain, not energy).
	if o := w.Apply("rest"); !o.OK || w.Energy() <= 0 {
		t.Fatalf("rest should recover energy: %+v (energy %d)", o, w.Energy())
	}
	if o := w.Apply("move_east"); !o.OK && o.Flag == "exhausted" {
		t.Errorf("after resting the Wawa should no longer be exhausted: %+v", o)
	}
}

// Eat restores energy and consumes the food; but when full, "too full" and the
// food remains (the memory-inducing moment).
func TestEnergy_EatAndTooFull(t *testing.T) {
	// Eat works when not full.
	w, _ := world.Parse("~~~~\n~@f~\n~~~~")
	w.Apply("move_east") // onto the food, energy MaxEnergy-1
	before := w.Energy()
	if o := w.Apply("eat"); !o.OK || w.Energy() <= before {
		t.Fatalf("eat should restore energy: %+v (energy %d→%d)", o, before, w.Energy())
	}
	if w.View().Here != "open ground" {
		t.Error("eaten food should be consumed (tile becomes open ground)")
	}

	// Too full: refill to max (rest) then eat → rejected, food remains.
	w2, _ := world.Parse("~~~~\n~@f~\n~~~~")
	w2.Apply("move_east") // onto food
	w2.Apply("rest")      // back to full
	o := w2.Apply("eat")
	if o.OK || o.Flag != "too_full" {
		t.Errorf("eating while full should be refused as too_full: %+v", o)
	}
	if w2.View().Here != "a patch of food" {
		t.Error("refused food must remain on the tile (worth remembering)")
	}
}

// Re-treading an already-visited cell is wearying: an explicit on-arrival signal
// and a bigger energy cost than a fresh step. (Never previewed — only felt here.)
func TestRevisitPenalty(t *testing.T) {
	w, _ := world.Parse("~~~~\n~@.~\n~~~~")
	e0 := w.Energy()
	w.Apply("move_east") // (1,1)→(2,1): new cell
	e1 := w.Energy()
	o := w.Apply("move_west") // back to (1,1): a revisit
	e2 := w.Energy()
	if !o.Revisit {
		t.Error("returning to the start cell should be flagged a revisit")
	}
	if !strings.Contains(o.Desc, "been here before") {
		t.Errorf("revisit should carry the wearying signal: %q", o.Desc)
	}
	// Decoupled from energy: a revisit costs the SAME energy as a fresh step —
	// the penalty is the signal + the turn, not an extra drain (no death-spiral).
	fresh, reworn := e0-e1, e1-e2
	if reworn != fresh {
		t.Errorf("revisit energy (%d) should equal a fresh step (%d) — decoupled", reworn, fresh)
	}
}

// Rest diminishes with consecutive use and is refreshed by reaching a new cell.
func TestRestDiminishesAndRefreshes(t *testing.T) {
	w, _ := world.Parse("~~~~~\n~@..~\n~~~~~") // room to make progress
	drain := func() {
		for w.Energy() > 5 {
			if !w.Apply("move_east").OK && !w.Apply("move_west").OK {
				break
			}
		}
	}
	drain()
	g1b := w.Energy()
	w.Apply("rest")
	g1 := w.Energy() - g1b
	// rest again without progress → less
	b2 := w.Energy()
	w.Apply("rest")
	g2 := w.Energy() - b2
	if g2 >= g1 {
		t.Errorf("consecutive rest should give less: first +%d, second +%d", g1, g2)
	}
}

// A tall landmark is a beacon: visible map-wide, with a bearing, a rough distance,
// and — across turns — whether the Wawa is gaining on it (the warmer/colder signal).
func TestBeacon_BearingDistanceAndTrend(t *testing.T) {
	// start (1,1), a tall stone at (8,1): Chebyshev 7 — far, but beacons are map-wide.
	w, _ := world.Parse("~~~~~~~~~~\n~@......A~\n~~~~~~~~~~")
	beacon := func(v prompt.View) (bool, string) {
		for _, s := range v.State {
			if strings.Contains(s, "a tall stone") {
				return true, s
			}
		}
		return false, ""
	}
	ok, line := beacon(w.View())
	if !ok {
		t.Fatal("a tall stone should be visible as a beacon from across the island (map-wide)")
	}
	if !strings.Contains(line, "east") {
		t.Errorf("beacon line should give a bearing (east), got %q", line)
	}
	if strings.Contains(line, "before") {
		t.Errorf("first-turn beacon should carry no trend yet, got %q", line)
	}
	w.Apply("move_east") // (2,1): closer
	if _, line = beacon(w.View()); !strings.Contains(line, "closer than before") {
		t.Errorf("after moving toward it, trend should be closer, got %q", line)
	}
	w.Apply("move_west") // back: farther
	if _, line = beacon(w.View()); !strings.Contains(line, "farther than before") {
		t.Errorf("after moving away, trend should be farther, got %q", line)
	}
}

// The sun is always present (the felt passage of time). At turn 0 it reads as dawn.
func TestBeacon_SunAlwaysPresent(t *testing.T) {
	var found bool
	for _, s := range island(t).View().State {
		if strings.Contains(s, "sun") && strings.Contains(s, "east") {
			found = true
		}
	}
	if !found {
		t.Error("every View should carry the sun line (dawn at turn 0)")
	}
}

// Tall landmarks are impassable (you cannot walk onto a mountain), and the refusal
// names the obstacle rather than defaulting to "water".
func TestBeacon_Impassable(t *testing.T) {
	w, _ := world.Parse("~~~~\n~@M~\n~~~~") // a mountain directly east
	o := w.Apply("move_east")
	if o.OK || o.Flag != "blocked" {
		t.Fatalf("moving into a mountain should be blocked: %+v", o)
	}
	if !strings.Contains(o.Desc, "mountain") {
		t.Errorf("a blocked move into a mountain should say so, got %q", o.Desc)
	}
}

// The warmer/colder trend restarts each trial — no carry-over of the previous
// trial's distances.
func TestBeacon_RespawnResetsTrend(t *testing.T) {
	w, _ := world.Parse("~~~~~~~~~~\n~@......A~\n~~~~~~~~~~")
	w.Apply("move_east") // establish a prior distance so a trend would show
	w.Respawn()
	for _, s := range w.View().State {
		if strings.Contains(s, "a tall stone") && strings.Contains(s, "before") {
			t.Errorf("after Respawn the first view should carry no trend, got %q", s)
		}
	}
}

// A clue can be read (its text), and reading is free (no energy) and offered in
// the menu while standing on it.
func TestClue_Read(t *testing.T) {
	w, _ := world.Parse("~~~~\n~@c~\n~~~~")
	w.SetClues([]string{"the goal lies east"})
	w.Apply("move_east") // onto the clue
	if !hasAction(w.View(), "read") {
		t.Error("standing on a clue should offer read")
	}
	e := w.Energy()
	o := w.Apply("read")
	if !o.OK || !strings.Contains(o.Desc, "the goal lies east") {
		t.Errorf("read should surface the clue text: %+v", o)
	}
	if w.Energy() != e {
		t.Errorf("reading should cost no energy (%d → %d)", e, w.Energy())
	}
}

// Read-once: after reading a clue, the read option disappears and a re-read
// yields no new text — the cell stops being an attractor sink.
func TestClue_ReadOnce(t *testing.T) {
	w, _ := world.Parse("~~~~\n~@c~\n~~~~")
	w.SetClues([]string{"go to the far shore"})
	w.Apply("move_east") // onto the clue
	o1 := w.Apply("read")
	if !o1.OK || !strings.Contains(o1.Desc, "far shore") {
		t.Fatalf("first read should give the text: %+v", o1)
	}
	if hasAction(w.View(), "read") {
		t.Error("after reading, 'read' should no longer be offered (de-sinked)")
	}
	o2 := w.Apply("read")
	if o2.OK || o2.Flag != "already_read" {
		t.Errorf("a re-read should be refused as already_read: %+v", o2)
	}
}

// Entering a spider bites (energy) and sets the breadcrumb's "why" for the next
// view; a subsequent move clears it (a 1-turn echo).
func TestSpider_BiteAndBreadcrumb(t *testing.T) {
	w, _ := world.Parse("~~~~\n~@S~\n~~~~")
	e := w.Energy()
	o := w.Apply("move_east") // onto the spider
	if !o.OK || !strings.Contains(o.Desc, "spider") || w.Energy() >= e {
		t.Fatalf("entering a spider should bite (energy down) + mention it: %+v (energy %d→%d)", o, e, w.Energy())
	}
	if cf := w.View().CameFrom; !strings.Contains(cf, "escaping a spider") {
		t.Errorf("breadcrumb should carry the why after a bite, got %q", cf)
	}
	w.Apply("move_west") // flee
	if cf := w.View().CameFrom; strings.Contains(cf, "spider") {
		t.Errorf("the spider breadcrumb should be a 1-turn echo (cleared after a move), got %q", cf)
	}
}

// The there-and-back quest: start on the device, take the key at the stone, return
// to the device. The goal flips at the key, and the return memory-beacon (bearing to
// the device) appears only after the key and only while away from it.
func TestQuest_RoundTrip(t *testing.T) {
	w, err := world.Parse("~~~~\n~DA~\n~~~~") // device (1,1) = start, stone/key (2,1)
	if err != nil {
		t.Fatal(err)
	}
	if !w.IsQuest() {
		t.Fatal("a world with a device should be a quest")
	}
	if term, ok := w.Terminal(); !ok || term != (world.Point{X: 1, Y: 1}) {
		t.Fatalf("terminal = %v,%v, want {1,1},true", term, ok)
	}
	if w.Pos() != (world.Point{X: 1, Y: 1}) {
		t.Fatalf("the Wawa should start on the device, got %v", w.Pos())
	}
	if w.HasKey() || w.QuestDone() {
		t.Fatal("at start: no key, not done")
	}
	if g := w.GoalDesc(); !strings.Contains(g, "key") {
		t.Errorf("forward goal should name the key, got %q", g)
	}
	if _, ok := w.TerminalBeaconLine(); ok {
		t.Error("no return memory-beacon before the key is taken")
	}
	// Take the key.
	o := w.Apply("move_east")
	if !o.OK || !w.HasKey() {
		t.Fatalf("stepping onto the stone should take the key: %+v", o)
	}
	if !strings.Contains(o.Desc, "key") {
		t.Errorf("key pickup should be announced: %q", o.Desc)
	}
	if w.QuestDone() {
		t.Error("not done yet — must return to the device")
	}
	if g := w.GoalDesc(); !strings.Contains(g, "device") {
		t.Errorf("goal should flip to the device, got %q", g)
	}
	// Return memory-beacon now points west (home) — the remembered bearing.
	line, ok := w.TerminalBeaconLine()
	if !ok || !strings.Contains(line, "west") || !strings.Contains(line, "device") {
		t.Errorf("return beacon should point west to the device, got %q,%v", line, ok)
	}
	// Return.
	w.Apply("move_west")
	if !w.QuestDone() {
		t.Fatalf("back at the device with the key should complete the quest: pos=%v key=%v", w.Pos(), w.HasKey())
	}
	if _, ok := w.TerminalBeaconLine(); ok {
		t.Error("standing on the device: no return beacon")
	}
	// Respawn resets the round trip.
	w.Respawn()
	if w.HasKey() || w.QuestDone() {
		t.Error("Respawn should reset the key and the quest")
	}
}

func TestQuest_IslandParse(t *testing.T) {
	w, err := world.Parse(world.QuestIsland)
	if err != nil {
		t.Fatal(err)
	}
	if !w.IsQuest() {
		t.Fatal("QuestIsland should be a quest world")
	}
	if term, _ := w.Terminal(); term != (world.Point{X: 1, Y: 1}) {
		t.Errorf("terminal/start = %v, want {1,1}", term)
	}
	if w.Pos() != (world.Point{X: 1, Y: 1}) {
		t.Errorf("start = %v, want {1,1}", w.Pos())
	}
	if tgt, ok := w.Target(); !ok || tgt != (world.Point{X: 13, Y: 7}) {
		t.Errorf("key/target = %v,%v, want {13,7},true", tgt, ok)
	}
}

func hasAction(v prompt.View, id string) bool {
	for _, a := range v.Actions {
		if a.ID == id {
			return true
		}
	}
	return false
}

func hasAnyMove(v prompt.View) bool {
	for _, a := range v.Actions {
		if strings.HasPrefix(a.ID, "move_") {
			return true
		}
	}
	return false
}

// At night the menu is only sleep + wait (no stumbling in the dark); sleeping carries
// the Wawa into daylight (movement restored); and the clock WRAPS — a fresh dawn comes
// after the night, so being benighted is a pause, not a dead end.
func TestSun_NightSleepWaitAndCycle(t *testing.T) {
	w, _ := world.Parse("~~~~~~\n~@...A~\n~~~~~~") // room to move east by day
	for i := 0; i < 70; i++ {                      // phases 0-4 are day (0-69); night begins at 70
		w.AdvanceTime()
	}
	v := w.View()
	if !hasAction(v, "sleep") || !hasAction(v, "wait") {
		t.Fatalf("at night the menu must offer sleep and wait")
	}
	if hasAnyMove(v) || hasAction(v, "rest") {
		t.Error("at night there should be no movement or rest, only sleep/wait")
	}
	night := false
	for _, s := range v.State {
		if strings.Contains(strings.ToLower(s), "night") {
			night = true
		}
	}
	if !night {
		t.Error("the sun line should read night at turn 70")
	}
	// Sleeping (~8h) carries past the one-phase night into daylight: moves return.
	o := w.Apply("sleep")
	if !o.OK {
		t.Fatalf("sleep should succeed: %+v", o)
	}
	v = w.View()
	if hasAction(v, "sleep") || !hasAnyMove(v) {
		t.Error("after sleeping it should be daylight again (moves restored, no sleep option)")
	}
	// The clock wraps on its own too: a full 84-turn cycle from dawn returns to dawn.
	w2, _ := world.Parse("~~~~~~\n~@...A~\n~~~~~~")
	for i := 0; i < 84; i++ {
		w2.AdvanceTime()
	}
	if !hasAnyMove(w2.View()) {
		t.Error("after a full day+night cycle, dawn should return with movement")
	}
}

func TestNeutrality_TileDescriptions(t *testing.T) {
	forbidden := map[string]bool{}
	for _, w := range []string{
		"he", "him", "his", "she", "her", "man", "woman", "boy", "girl", "lady",
		"tower", "temple", "castle", "shrine", "village", "hut",
		"desert", "savanna", "jungle", "tundra", "oasis", "forest",
	} {
		forbidden[w] = true
	}
	// Assemble a real turn and scan its full agent-facing text.
	text := prompt.SystemPromptMemory + "\n" + prompt.Assemble(island(t).View(), rand.New(rand.NewSource(3)))
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if forbidden[word] {
			t.Errorf("agent-facing text contains forbidden token %q:\n%s", word, text)
		}
	}
}
