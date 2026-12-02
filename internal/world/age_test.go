// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package world_test

import (
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

// TestAgePhrase pins the calendar-age buckets off the diegetic day clock (dayCycle = 84
// turns/day). A memory created at clock 0, viewed N days later, reads in calendar terms.
func TestAgePhrase(t *testing.T) {
	w, err := world.Parse(world.TinyQuest)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	const dayCycle = 84

	check := func(wantDays int, want string) {
		t.Helper()
		if got := w.AgePhrase(0); got != want {
			t.Fatalf("after %d day(s): AgePhrase(0)=%q, want %q", wantDays, got, want)
		}
	}
	check(0, "today")
	advance(w, dayCycle)
	check(1, "yesterday")
	advance(w, dayCycle)
	check(2, "2 days ago")
	advance(w, dayCycle*5) // now 7 days
	check(7, "last week")
	advance(w, dayCycle*7) // now 14 days
	check(14, "2 weeks ago")
}

func advance(w *world.World, n int) {
	for i := 0; i < n; i++ {
		w.AdvanceTime()
	}
}
