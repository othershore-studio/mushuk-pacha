// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package world_test

import (
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

// Layout serializes the static grid faithfully (row-major ASCII tile codes) and
// reports the device (Terminal) and goal (Spire/Target) cells.
func TestLayout(t *testing.T) {
	w, err := world.Parse("~~~~~\n~D..~\n~.AM~\n~~~~~")
	if err != nil {
		t.Fatal(err)
	}
	l := w.Layout()
	if l.W != 5 || l.H != 4 || len(l.Rows) != 4 {
		t.Fatalf("dims: w=%d h=%d rows=%d", l.W, l.H, len(l.Rows))
	}
	want := []string{"~~~~~", "~D..~", "~.AM~", "~~~~~"}
	for i, r := range want {
		if l.Rows[i] != r {
			t.Errorf("row %d = %q, want %q", i, l.Rows[i], r)
		}
	}
	if l.Terminal == nil || *l.Terminal != [2]int{1, 1} {
		t.Errorf("terminal = %v, want [1 1]", l.Terminal)
	}
	if l.Target == nil || *l.Target != [2]int{2, 2} {
		t.Errorf("target = %v, want [2 2]", l.Target)
	}
}
