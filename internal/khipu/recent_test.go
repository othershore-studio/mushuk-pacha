// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package khipu_test

import (
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/khipu"
)

// TestRecent pins the temporal retrieval axis: newest-created first, capped at available.
func TestRecent(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "a", "first", nil)
	s.Remember(2, "b", "second", nil)
	s.Remember(3, "c", "third", nil)

	got := s.Recent(2)
	if len(got) != 2 || got[0].Name != "c" || got[1].Name != "b" {
		a, b := namesOf(got)
		t.Fatalf("Recent(2) newest-first failed: got %q, %q", a, b)
	}
	if n := len(s.Recent(10)); n != 3 {
		t.Fatalf("Recent(10) should cap at the 3 available, got %d", n)
	}
	if s.Recent(0) != nil {
		t.Fatal("Recent(0) should return nil")
	}
}

func namesOf(ns []khipu.Node) (string, string) {
	a, b := "", ""
	if len(ns) > 0 {
		a = ns[0].Name
	}
	if len(ns) > 1 {
		b = ns[1].Name
	}
	return a, b
}
