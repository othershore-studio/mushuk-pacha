// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package prompt_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode"

	"github.com/othershore-studio/mushuk-pacha/internal/prompt"
)

// ExampleAssemble documents the rendered shape and pins the seeded shuffle order
// (note the menu came out shuffled, not in input order).
func ExampleAssemble() {
	v := prompt.View{
		Here:     "a high place",
		Sights:   []prompt.Sight{{Dir: "north", Desc: "a path"}, {Dir: "east", Desc: "a tall stone"}},
		CameFrom: "south",
		Memories: []prompt.Memory{{Text: "the tall stone stands where two paths cross"}},
		Actions: []prompt.Action{
			{ID: "move_north", Label: "move north"},
			{ID: "move_east", Label: "move east"},
			{ID: "look", Label: "look closely"},
		},
	}
	fmt.Println(prompt.Assemble(v, rand.New(rand.NewSource(1))))
	// Output:
	// Where you are: a high place
	// Around you:
	//   - north: a path
	//   - east: a tall stone
	// You came from: south
	// Comes to mind:
	//   - the tall stone stands where two paths cross
	// You can:
	//   - move north
	//   - look closely
	//   - move east
}

// neutralView is a representative turn with only neutral, low-association
// content, so anything non-neutral in a rendered prompt comes from the
// assembler's own template — which is what the neutrality guard pins.
func neutralView() prompt.View {
	return prompt.View{
		Here:     "a high place",
		Sights:   []prompt.Sight{{Dir: "north", Desc: "a path"}, {Dir: "east", Desc: "a tall stone"}},
		CameFrom: "south",
		Memories: []prompt.Memory{{Text: "the tall stone stands where two paths cross"}},
		Actions: []prompt.Action{
			{ID: "move_north", Label: "move north"},
			{ID: "move_east", Label: "move east"},
			{ID: "look", Label: "look closely"},
		},
	}
}

func rng(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

// Deterministic: same view + same seed → byte-identical prompt (reproducible runs).
func TestAssemble_Deterministic(t *testing.T) {
	v := neutralView()
	a := prompt.Assemble(v, rng(1))
	b := prompt.Assemble(v, rng(1))
	if a != b {
		t.Fatalf("same seed produced different prompts:\n--- a ---\n%s\n--- b ---\n%s", a, b)
	}
}

// Every available action appears exactly once, whatever the shuffle.
func TestAssemble_AllActionsPresent(t *testing.T) {
	v := neutralView()
	for seed := int64(0); seed < 20; seed++ {
		out := prompt.Assemble(v, rng(seed))
		for _, a := range v.Actions {
			if !strings.Contains(out, a.Label) {
				t.Fatalf("seed %d: action %q missing from:\n%s", seed, a.Label, out)
			}
		}
	}
}

// The menu actually shuffles: across seeds, the relative order of two actions
// must change at least once (it is not a no-op or a fixed sort).
func TestAssemble_MenuShuffles(t *testing.T) {
	v := neutralView()
	northFirst := map[bool]int{}
	for seed := int64(0); seed < 40; seed++ {
		out := prompt.Assemble(v, rng(seed))
		n, e := strings.Index(out, "move north"), strings.Index(out, "move east")
		if n < 0 || e < 0 {
			t.Fatalf("seed %d: labels missing", seed)
		}
		northFirst[n < e]++
	}
	if northFirst[true] == 0 || northFirst[false] == 0 {
		t.Fatalf("menu order never varied across 40 seeds (true=%d false=%d) — shuffle is a no-op",
			northFirst[true], northFirst[false])
	}
}

// NOW-only: empty sections are omitted (no history/placeholder noise). The first
// turn has no came-from; a quiet mind injects no recollections.
func TestAssemble_OmitsEmptySections(t *testing.T) {
	v := prompt.View{
		Here:    "a flat clearing",
		Actions: []prompt.Action{{ID: "wait", Label: "wait"}},
	}
	out := prompt.Assemble(v, rng(1))
	for _, forbidden := range []string{"You came from", "Comes to mind", "Around you"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("empty view should omit %q, got:\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, "You can:") || !strings.Contains(out, "- wait") {
		t.Errorf("want the action menu, got:\n%s", out)
	}
}

// Renders only what the View carries — never the full map or invented entities.
func TestAssemble_RendersOnlyProvided(t *testing.T) {
	out := prompt.Assemble(neutralView(), rng(1))
	for _, absent := range []string{"castle", "village", "Mushuk", "Khipu", "map"} {
		if strings.Contains(strings.ToLower(out), strings.ToLower(absent)) {
			t.Errorf("prompt leaked %q not present in the view:\n%s", absent, out)
		}
	}
}

// Second person: the prompt addresses the agent as "you".
func TestAssemble_SecondPerson(t *testing.T) {
	out := prompt.Assemble(neutralView(), rng(1))
	if !strings.Contains(out, "you") && !strings.Contains(out, "You") {
		t.Errorf("want second-person address, got:\n%s", out)
	}
}

// The neutrality guard: neither the assembled turn prompt (over neutral inputs)
// nor the fixed system prompt may contain a gendered or role-identity token.
// This is the test that catches a careless future edit to a template string.
func TestNeutrality_NoForbiddenTokens(t *testing.T) {
	forbidden := map[string]bool{}
	for _, w := range []string{
		// gendered pronouns / nouns
		"he", "him", "his", "himself", "she", "her", "hers", "herself",
		"man", "men", "woman", "women", "boy", "boys", "girl", "girls",
		"male", "female", "lady", "ladies", "gentleman", "sir", "madam",
		"mister", "mr", "mrs", "ms",
		// family roles (gendered)
		"father", "mother", "son", "daughter", "brother", "sister",
		"king", "queen", "prince", "princess",
		// role-nouns that skew in training data
		"explorer", "adventurer", "hero", "heroine", "warrior", "knight",
		"traveler", "traveller", "wanderer", "pilgrim",
	} {
		forbidden[w] = true
	}

	check := func(label, text string) {
		for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if forbidden[w] {
				t.Errorf("%s contains forbidden identity token %q:\n%s", label, w, text)
			}
		}
	}
	check("SystemPromptMemory", prompt.SystemPromptMemory)
	check("SystemPromptNoMemory", prompt.SystemPromptNoMemory)
	// Check the assembled turn prompt over several shuffles.
	for seed := int64(0); seed < 10; seed++ {
		check("Assemble", prompt.Assemble(neutralView(), rng(seed)))
	}
}

// The memory regime selects the self-model: the intentional-memory prompt by default,
// the no-memory control under -khipu-off.
func TestSystemPromptFor(t *testing.T) {
	if prompt.SystemPromptFor(false) != prompt.SystemPromptMemory {
		t.Errorf("default regime should return the intentional-memory prompt")
	}
	if prompt.SystemPromptFor(true) != prompt.SystemPromptNoMemory {
		t.Errorf("-khipu-off should return the no-memory prompt")
	}
	// The memory prompt must actually tell the model to store + recall deliberately; the
	// no-memory control must NOT promise remembering (no memory tools exist there).
	if !strings.Contains(prompt.SystemPromptMemory, "remember it") || !strings.Contains(prompt.SystemPromptMemory, "recall it") {
		t.Errorf("the memory prompt must instruct deliberate store + recall")
	}
	if strings.Contains(prompt.SystemPromptNoMemory, "remember it") || strings.Contains(prompt.SystemPromptNoMemory, "recall it") {
		t.Errorf("the no-memory prompt must not promise remembering")
	}
	// Both state the fresh-moment frame.
	for _, p := range []string{prompt.SystemPromptMemory, prompt.SystemPromptNoMemory} {
		if !strings.Contains(p, "Each moment stands alone") {
			t.Errorf("every self-model should state the fresh-moment frame")
		}
	}
}
