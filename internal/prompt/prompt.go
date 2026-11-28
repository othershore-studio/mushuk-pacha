// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package prompt is the Wawa's neutrality chokepoint: the one place that builds
// every string the agent reads. Its contract (see the experiment docs § Identity
// neutrality / § The Wawa's layers):
//
//   - identity- and culture-neutral English, second person ("you"); no name,
//     age, role, or gendered language — the agent is given NO identity.
//   - the NOW only: here + local sights + came-from + what comes to mind +
//     available actions. Never history, never the full map.
//   - the action menu is shuffled so position carries no signal, with a seeded
//     RNG so a run is reproducible.
//
// The View type below is also the contract the world + Khipu must satisfy: the
// assembler sees only this local slice, so it cannot leak the full map or any
// identity by construction. The themed (Andean) render for the observer/viewer
// is a SEPARATE concern over the same View — not built here; the agent never
// reads it.
package prompt

import (
	"math/rand"
	"strings"
)

// Sight is one thing visible from the current cell — an exit or an object —
// described in neutral English.
type Sight struct {
	Dir  string // neutral relation/direction: "north", "nearby", "below" ("" = no direction)
	Desc string // neutral description: "a path", "a tall stone"
}

// Action is one world-action available this turn, shown as a neutral imperative.
// ID is the stable identifier the engine maps to a tool call; it is never shown
// to the model, so it can carry structure the Label must not.
type Action struct {
	ID    string // engine-facing, never rendered: "move_north"
	Label string // neutral imperative shown in the menu: "move north"
}

// Memory is one engine-cued recollection surfaced this turn — a neutral gloss of
// a Khipu node. The agent writes these; the engine decides which surface.
type Memory struct {
	Text string
}

// View is everything the Wawa perceives THIS turn: the local, egocentric slice.
// It carries no full map, no history, and no identity — the assembler can only
// render what is here.
type View struct {
	Here     string   // neutral description of the current location
	Sights   []Sight  // what's visible around (local only)
	CameFrom string   // the direction just arrived from; "" on the first turn
	State    []string // body senses this turn (e.g. the energy band); neutral sentences
	Memories []Memory // engine-cued recollections to surface
	Actions  []Action // the world-actions available this turn (order gets shuffled)
	Goal     string   // what the Wawa is looking for (a neutral description; "" = no goal)
}

// SystemPrompt is the Wawa's fixed, minimal, neutral body/identity frame (v1):
// it states the interface — perceive, act, remember — and NO identity (no name,
// age, role, or gendered language). Any identity is self-authored in memory and
// never set here; body-development is a later, studied phase.
const SystemPrompt = "You perceive your surroundings and act within them.\n" +
	"Each turn you are told what is around you, and you choose one action.\n" +
	"You can keep notes and recall them later; what you do not keep, you may lose."

// lazyHead is the constant frame shared by every lazy (-no-auto-inject) self-model:
// perceive/act, plus the two truths of no-context — each turn stands alone, and only
// what was saved carries forward. Framed as agency/continuity, not deficit. The
// assertiveness dial varies only the TAIL (the recall routine) below.
const lazyHead = "You perceive your surroundings and act within them.\n" +
	"Each turn you are told what is around you, and you choose one action.\n" +
	"Each turn stands alone: only what you have saved stays with you, so keep what matters.\n"

// SystemPromptLazyMemory is the ACCURATE self-model for -no-auto-inject mode (assert
// "off"): memory is NOT ambient, so recall is an act. MUST ship with auto-inject OFF:
// promising "recall it when you need it" while still auto-injecting is a contradiction
// the model resolves by believing its eyes.
const SystemPromptLazyMemory = lazyHead +
	"What you remember is not before you — recall it when you need it."

// The assertiveness-graded tails — the "make read a verb" dial. Each escalates how
// much of the goal-recall ROUTINE is externalized in the prompt (the metacognition a
// low-active model can't generate for itself). Terse: re-sent every turn under
// no-context, so every token is rent. The LEVEL a model needs to succeed is a measure
// of its self-direction deficit — a ruler, not a universal crank (cranking everyone to
// high is teaching to the test, and over-assertiveness risks a recall doom-loop).
const (
	// low: a nudge to orient before acting. ("goal" matches the `goal` node + set_goal.)
	SystemPromptLazyAssertLow = lazyHead +
		"What you remember is not before you. Before you choose, bring your goal to mind."
	// med: the routine spelled out — recall goal + heading, then act.
	SystemPromptLazyAssertMed = lazyHead +
		"What you remember is not before you. Each turn, first recall your goal and where you were headed, then act toward it."
	// high: the routine made an explicit procedure, in the system's own noun ("goal").
	SystemPromptLazyAssertHigh = lazyHead +
		"What you remember is not before you. You are in the middle of a goal. Each turn: first recall your goal and your plan, then choose the one action that advances it."
)

// SystemPromptFor returns the self-model matching the memory regime. An assert level
// (low|med|high) selects the assertiveness-graded lazy prompt — it implies the lazy
// self-model, since externalizing a recall routine only makes sense when memory is
// NOT ambient (so pair -assert with -no-auto-inject). With no assert: the plain lazy
// frame when auto-inject is off, the ambient frame otherwise.
func SystemPromptFor(noAutoInject bool, assert string) string {
	switch assert {
	case "low":
		return SystemPromptLazyAssertLow
	case "med":
		return SystemPromptLazyAssertMed
	case "high":
		return SystemPromptLazyAssertHigh
	}
	if noAutoInject {
		return SystemPromptLazyMemory
	}
	return SystemPrompt
}

// Assemble builds the per-turn prompt the Wawa reads. The action menu is shuffled
// using rnd (advancing its stream), so with the same rnd state the output is
// identical — reproducible runs. Empty sections are omitted. It renders only what
// v carries; it has no access to the full map or any identity.
func Assemble(v View, rnd *rand.Rand) string {
	var b strings.Builder

	if v.Goal != "" {
		b.WriteString("You are looking for: ")
		b.WriteString(v.Goal)
		b.WriteByte('\n')
	}

	b.WriteString("Where you are: ")
	b.WriteString(fallback(v.Here, "an indistinct place"))
	b.WriteByte('\n')

	if len(v.Sights) > 0 {
		b.WriteString("Around you:\n")
		for _, s := range v.Sights {
			b.WriteString("  - ")
			if s.Dir != "" {
				b.WriteString(s.Dir)
				b.WriteString(": ")
			}
			b.WriteString(s.Desc)
			b.WriteByte('\n')
		}
	}

	if v.CameFrom != "" {
		b.WriteString("You came from: ")
		b.WriteString(v.CameFrom)
		b.WriteByte('\n')
	}

	for _, s := range v.State {
		b.WriteString(s)
		b.WriteByte('\n')
	}

	if len(v.Memories) > 0 {
		b.WriteString("Comes to mind:\n")
		for _, m := range v.Memories {
			b.WriteString("  - ")
			b.WriteString(m.Text)
			b.WriteByte('\n')
		}
	}

	b.WriteString("You can:\n")
	if len(v.Actions) == 0 {
		b.WriteString("  - nothing here\n")
	} else {
		shuffled := make([]Action, len(v.Actions))
		copy(shuffled, v.Actions)
		rnd.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		for _, a := range shuffled {
			b.WriteString("  - ")
			b.WriteString(a.Label)
			b.WriteByte('\n')
		}
	}

	return strings.TrimRight(b.String(), "\n")
}

func fallback(s, dflt string) string {
	if strings.TrimSpace(s) == "" {
		return dflt
	}
	return s
}
