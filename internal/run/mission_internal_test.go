// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

import "testing"

// The log's contract: first discovered mission is free (auto-active), later ones land
// Pending, exactly one is active, the agent can switch, completing clears active, and
// a re-discovered ID doesn't duplicate.
func TestMissionLog(t *testing.T) {
	l := NewMissionLog()

	// First discovered goal is free — auto-activated.
	a := l.Add(&Mission{ID: "device-1", Desc: "fetch the key", Target: [2]int{13, 7}, HasTarget: true})
	if l.Active() != a || a.Status != ActiveMission {
		t.Fatalf("first mission should auto-activate, got active=%v status=%v", l.Active(), a.Status)
	}

	// A second discovery lands Pending (the agent chooses), active unchanged.
	b := l.Add(&Mission{ID: "device-2", Desc: "a second device", Target: [2]int{3, 3}, HasTarget: true, PIN: "0000"})
	if b.Status != Pending || l.Active() != a {
		t.Fatalf("second mission should be pending and not steal active, got %v / active=%v", b.Status, l.Active())
	}

	// Re-discovering device-1 doesn't duplicate.
	if again := l.Add(&Mission{ID: "device-1", Desc: "dup"}); again != a || len(l.All()) != 2 {
		t.Fatalf("re-adding an ID must return the existing mission and not duplicate; have %d", len(l.All()))
	}

	// The agent switches focus to device-2; device-1 falls back to Pending.
	if !l.Activate("device-2") || l.Active() != b || a.Status != Pending {
		t.Fatalf("activate should switch and demote the old active; active=%v a=%v", l.Active(), a.Status)
	}
	if len(l.Pending()) != 1 || l.Pending()[0] != a {
		t.Errorf("device-1 should be the lone pending, got %v", l.Pending())
	}

	// Completing the active one clears active (no auto-advance — caller sequences next).
	if !l.Complete("device-2") || l.Active() != nil {
		t.Fatalf("completing active should clear active; active=%v", l.Active())
	}
	if len(l.Done()) != 1 || l.Done()[0] != b {
		t.Errorf("device-2 should be the lone done, got %v", l.Done())
	}

	// A done mission can't be re-activated.
	if l.Activate("device-2") {
		t.Error("a done mission must not re-activate")
	}

	// The agent picks up device-1 again as the new focus — the quest continues.
	if !l.Activate("device-1") || l.Active() != a {
		t.Errorf("should be able to activate a pending mission; active=%v", l.Active())
	}
}
