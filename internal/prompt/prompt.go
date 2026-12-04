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
	Mission  []string // the active mission + current objective (+ its bearing); rendered FIRST — the top of the percept
	Memories []Memory // engine-cued recollections to surface (unused since auto-inject was removed)
	Actions  []Action // the world-actions available this turn (order gets shuffled)
	Goal     string   // what the Wawa is looking for (a neutral description; "" = no goal / mission-driven)
}

// SystemPromptMemory is the Wawa's self-model under the 3-pillar design: perceive/act,
// NO identity (self-authored in memory, never set here), and — the core — an accurate,
// strongly-encouraging account of how its memory works. Nothing is auto-surfaced: each
// moment is fresh; only the senses, the current objective, and the backpack are before
// it; and anything it will need later (a code, a place, a fact) must be deliberately
// stored on sight and deliberately recalled when needed. This prompt is the main lever
// for memory use (the tool descriptions are the other half); re-sent every turn, so
// kept terse.
//
// ⚠ UNDER REVIEW — wording to be finalized with Daniel before any run.
const SystemPromptMemory = "You perceive your surroundings and act within them.\n" +
	"Each turn you are told what is around you, and you choose one action.\n" +
	"Each moment stands alone. Nothing carries from turn to turn except what you have saved — only your senses, your current objective, and your backpack are before you now.\n" +
	"Your memory is not shown to you. The instant you learn something you will need later — a code, a place, a fact — remember it, or it is gone. When you need something you learned before, recall it; it will not appear on its own.\n" +
	"When you are unsure, recall before you act."

// SystemPromptNoMemory is the -khipu-off control: no memory tools exist, so the prompt
// makes no promise about remembering (that would be a contradiction the model resolves
// by believing its eyes).
const SystemPromptNoMemory = "You perceive your surroundings and act within them.\n" +
	"Each turn you are told what is around you, and you choose one action.\n" +
	"Each moment stands alone; only your senses, your current objective, and your backpack are before you."

// MapGuidance is appended to the system prompt under -map: the Wawa is given a map TOOL
// (an on-demand spatial aid — the per-turn View still carries no map, so context stays minimal).
const MapGuidance = "You have a map of the area. Before you move, call look_at_map to see it — it shows the terrain, your position (@), and your goal (X). Use it to plan a route around obstacles such as water or mountains. Exploring to learn the terrain is fine."

// DetourGuidance is appended to the system prompt under -detour: it counters the
// objective-greedy pull (charge the bearing straight into an obstacle) by granting
// explicit permission to move AWAY from the goal temporarily. The A/B test for
// "won't vs can't" — if a compass-only run crosses a forcing obstacle with this line
// present, the route-planning capability was there, suppressed by the greedy prior.
const DetourGuidance = "The shortest way to your goal may be blocked by water or mountains you cannot cross. When the direction toward your goal is blocked, do not keep pushing against it — move along the barrier, even away from the goal for a while, until the way opens; a path that leads away for a time can still be the only way through."

// FowGuidance is appended under -fow-map: the map fills in as the Wawa explores (fog-of-war) and
// REMEMBERS what it has seen — the spatial-memory arm. The point is recall: a crossing found once
// stays on the map for the return leg.
const FowGuidance = "You have a map that fills in as you explore — call look_at_map to see it. It shows the terrain you have already discovered ('?' = not yet seen) and your position (@). What you have seen STAYS on the map, so use it to remember where things are — such as a way across water you found earlier — and to plan routes around obstacles you have discovered."

// SystemPromptFor returns the self-model for the memory regime: the no-memory control
// under -khipu-off, else the intentional-memory self-model.
func SystemPromptFor(khipuOff bool) string {
	if khipuOff {
		return SystemPromptNoMemory
	}
	return SystemPromptMemory
}

// Assemble builds the per-turn prompt the Wawa reads. The action menu is shuffled
// using rnd (advancing its stream), so with the same rnd state the output is
// identical — reproducible runs. Empty sections are omitted. It renders only what
// v carries; it has no access to the full map or any identity.
func Assemble(v View, rnd *rand.Rand) string {
	var b strings.Builder

	// The mission + current objective go FIRST — the most prominent thing the Wawa reads.
	for _, line := range v.Mission {
		b.WriteString(line)
		b.WriteByte('\n')
	}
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
