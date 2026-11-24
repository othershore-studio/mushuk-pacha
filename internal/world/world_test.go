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
	text := prompt.SystemPrompt + "\n" + prompt.Assemble(island(t).View(), rand.New(rand.NewSource(3)))
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if forbidden[word] {
			t.Errorf("agent-facing text contains forbidden token %q:\n%s", word, text)
		}
	}
}
