// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

import (
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/khipu"
	"github.com/othershore-studio/mushuk-pacha/internal/world"
)

// TestSoftlockDetection pins the unwinnable-quest detector: once the one-time PIN
// is consumed and the key is in hand, the run is softlocked iff the PIN can be
// recovered from neither the held heading nor any stored memory.
func TestSoftlockDetection(t *testing.T) {
	w, err := world.Parse(world.TinyQuest)
	if err != nil {
		t.Fatalf("parse quest world: %v", err)
	}
	r := &Runner{w: w, k: khipu.New(), pin: "0544"}
	r.terminalChecked = true

	if r.softlocked(false) {
		t.Fatal("no key yet: forward leg, must not softlock")
	}
	if !r.softlocked(true) {
		t.Fatal("key taken + PIN stored nowhere: must softlock")
	}

	// PIN echoed in the held heading → recoverable every turn.
	r.heading = "return to the device and enter 0544"
	if r.softlocked(true) {
		t.Fatal("PIN in heading: recoverable, must not softlock")
	}
	r.heading = ""

	// PIN present in a stored memory → recallable.
	r.k.Remember(0, "device", "the device needs a key and the PIN is 0544", nil)
	if r.softlocked(true) {
		t.Fatal("PIN in memory: recoverable, must not softlock")
	}

	// A PIN-less note must NOT count as recoverable (the real seed-1 failure: the
	// agent kept re-noting the place without the digits).
	r2 := &Runner{w: w, k: khipu.New(), pin: "0544", terminalChecked: true}
	r2.k.Remember(0, "device", "I am at the device but I do not know the PIN", []string{"device", "pin"})
	if !r2.softlocked(true) {
		t.Fatal("note mentions PIN but lacks the digits: still unrecoverable, must softlock")
	}

	// Before the terminal is ever checked, nothing is lost yet.
	r3 := &Runner{w: w, k: khipu.New(), pin: "0544"}
	if r3.softlocked(true) {
		t.Fatal("terminal not checked: PIN not yet consumed, must not softlock")
	}

	// Already unlocked → done, never softlocked.
	r4 := &Runner{w: w, k: khipu.New(), pin: "0544", terminalChecked: true, unlocked: true}
	if r4.softlocked(true) {
		t.Fatal("already unlocked: must not softlock")
	}
}
