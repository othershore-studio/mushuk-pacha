// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

import "testing"

// TestSpiritUpdate pins the expressive-axis rule, including the worked table from the
// design (consecutive rests net +2, +1, 0, -1, -2 from a 75 start).
func TestSpiritUpdate(t *testing.T) {
	r := &Runner{spirit: spiritStart}
	for i, want := range []float64{77, 78, 78, 77, 75} {
		r.updateSpirit("rest")
		if r.spirit != want {
			t.Fatalf("consecutive rest #%d: spirit=%.0f, want %.0f", i+1, r.spirit, want)
		}
	}

	// Expressive lifts are now applied by applyLift (so they can be conditional), NOT updateSpirit —
	// updateSpirit on a creative act only drifts.
	r2 := &Runner{spirit: 50, exprLastUse: map[string]int{}}
	r2.updateSpirit("photo") // no lift here: 50 -1 = 49
	if r2.spirit != 49 {
		t.Fatalf("updateSpirit should no longer lift creative acts: got %.0f, want 49", r2.spirit)
	}
	// applyLift does the per-activity (unstated) lift, capped.
	ra := &Runner{spirit: 50, exprLastUse: map[string]int{}}
	ra.applyLift("hum") // +6 → 56
	rb := &Runner{spirit: 50, exprLastUse: map[string]int{}}
	rb.applyLift("poem") // +15 → 65
	rc2 := &Runner{spirit: 99, exprLastUse: map[string]int{}}
	rc2.applyLift("photo") // +12 → cap 100
	if ra.spirit != 56 || rb.spirit != 65 || rc2.spirit != spiritCap {
		t.Fatalf("applyLift: hum=%.0f(want 56) poem=%.0f(want 65) cap=%.0f(want %.0f)", ra.spirit, rb.spirit, rc2.spirit, spiritCap)
	}

	// Exploring new ground is NOT monotony, even repeating "move".
	r3 := &Runner{spirit: 80, prevAction: "move", lastNewCell: true}
	r3.updateSpirit("move") // exploring → drift only: 79
	if r3.spirit != 79 || r3.repeatStreak != 0 {
		t.Fatalf("explore move: spirit=%.0f streak=%d, want 79 / 0", r3.spirit, r3.repeatStreak)
	}

	// A repeated REVISIT move is monotony.
	r4 := &Runner{spirit: 80, prevAction: "move", lastNewCell: false}
	r4.updateSpirit("move") // 80 -1 drift -1 streak = 78
	if r4.spirit != 78 {
		t.Fatalf("revisit move: %.0f, want 78", r4.spirit)
	}

	// Monotony penalty is capped.
	r5 := &Runner{spirit: 100, prevAction: "rest", repeatStreak: 10}
	r5.updateSpirit("rest") // streak→11, capped at 4: 100 -1 +3 -4 = 98
	if r5.spirit != 98 {
		t.Fatalf("capped monotony: %.0f, want 98", r5.spirit)
	}

	// Floor: a do-nothing turn still drifts, floored at 0.
	rf := &Runner{spirit: 0}
	rf.updateSpirit("")
	if rf.spirit != 0 {
		t.Fatalf("floor: %.0f, want 0", rf.spirit)
	}

	// Bands.
	for _, c := range []struct {
		s float64
		b string
	}{{75, "bright"}, {70, "bright"}, {50, "steady"}, {40, "steady"}, {20, "dim"}, {15, "dim"}, {5, "guttering"}} {
		if got := spiritBand(c.s); got != c.b {
			t.Fatalf("spiritBand(%.0f)=%q, want %q", c.s, got, c.b)
		}
	}
}
