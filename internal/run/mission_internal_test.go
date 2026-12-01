// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

import "testing"

// The log's contract: first discovered mission is free (auto-active); objectives
// advance one at a time (only Current visible); finishing the last objective completes
// the mission and auto-chains the next MAIN pending one; sidequests don't auto-activate;
// re-discovered IDs don't duplicate.
func TestMissionLog(t *testing.T) {
	l := NewMissionLog()

	// First discovered mission is free — auto-activated. Two objectives; only the
	// first is Current.
	m := l.Add(&Mission{ID: "unlock", Name: "Unlock the device", Main: true, Objectives: []Objective{
		{Name: "fetch the key", Target: [2]int{13, 7}, HasTarget: true},
		{Name: "unlock the device", Target: [2]int{1, 1}, HasTarget: true},
	}})
	if l.Active() != m || m.Status != ActiveMission {
		t.Fatalf("first mission should auto-activate")
	}
	if c := m.Current(); c == nil || c.Name != "fetch the key" {
		t.Fatalf("current objective should be the first: %+v", m.Current())
	}

	// A second MAIN mission lands Pending and doesn't steal active.
	next := l.Add(&Mission{ID: "escape", Name: "Escape the island", Main: true, Objectives: []Objective{{Name: "reach the shore"}}})
	if next.Status != Pending || l.Active() != m {
		t.Fatalf("second mission should be pending, active unchanged")
	}
	// A sidequest, also pending.
	l.Add(&Mission{ID: "collect", Name: "Gather coins", Main: false, Objectives: []Objective{{Name: "find a coin"}}})

	// Re-discovery doesn't duplicate.
	if l.Add(&Mission{ID: "unlock"}) != m || len(l.All()) != 3 {
		t.Fatalf("re-adding an ID must not duplicate; have %d", len(l.All()))
	}

	// Complete objective 1 → mission continues, objective 2 is now Current.
	done, active := l.CompleteActiveObjective()
	if done || active != m || m.Current() == nil || m.Current().Name != "unlock the device" {
		t.Fatalf("obj1 done should advance to obj2, mission not complete: done=%v cur=%+v", done, m.Current())
	}

	// Complete objective 2 → mission done, and the next MAIN (escape) auto-chains.
	// The sidequest (collect) must NOT be chosen.
	done, active = l.CompleteActiveObjective()
	if !done || active == nil || active.ID != "escape" {
		t.Fatalf("finishing the last objective should complete + chain the next MAIN, got done=%v active=%v", done, active)
	}
	if m.Status != DoneMission || l.Active().ID != "escape" {
		t.Fatalf("unlock should be done; escape active")
	}

	// Finish escape (1 objective) → no MAIN left; only the sidequest remains pending →
	// nothing auto-activates (caller prompts to pick).
	done, active = l.CompleteActiveObjective()
	if !done || active != nil || l.Active() != nil {
		t.Fatalf("no main left → no auto-activation; got done=%v active=%v", done, active)
	}
	if len(l.Pending()) != 1 || l.Pending()[0].ID != "collect" {
		t.Errorf("the sidequest should be the lone pending, got %v", l.Pending())
	}
	// The Wawa can pick the sidequest.
	if !l.Activate("collect") || l.Active().ID != "collect" {
		t.Errorf("should be able to activate the pending sidequest")
	}
}
