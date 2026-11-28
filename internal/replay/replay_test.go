// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package replay

import "testing"

// Folding a small synthetic log reconstructs the run state WITHOUT any khipu.json:
// turn frames carry the world + acts, memory ops are classified (write/read/surface),
// the carried-forward target survives a turn that omits it, and start/trial/end are
// absorbed into State. This is the contract the live tailer and any renderer rely on.
func TestState_FoldsLog(t *testing.T) {
	s := NewState()

	lines := []string{
		`{"event":"start","config":{"model":"Gemma","seed":7,"no_auto_inject":true}}`,
		`{"event":"turn","turn":0,"world":{"pos":[2,1],"target":[13,7],"energy":29,"has_key":false},"percept":{"recalled":[]},"acts":[{"tool":"remember_here","args":{"note":"PIN is 0544"}},{"tool":"move","args":{"direction":"east"}}]}`,
		`{"event":"turn","turn":1,"world":{"pos":[3,1],"energy":28,"has_key":false},"acts":[{"tool":"recall","args":{"query":"PIN"}}]}`,
		`{"event":"turn","turn":2,"world":{"pos":[3,1],"energy":27,"has_key":true},"acts":[{"tool":"move","args":{"direction":"east"}}]}`,
		`{"event":"trial","trial":{"reached":true}}`,
		`{"event":"end","note":"done"}`,
	}

	var frames []Frame
	for _, ln := range lines {
		f, ok, err := s.Apply([]byte(ln))
		if err != nil {
			t.Fatalf("Apply(%s): %v", ln, err)
		}
		if ok {
			frames = append(frames, f)
		}
	}

	if len(frames) != 3 {
		t.Fatalf("want 3 turn frames, got %d", len(frames))
	}
	if !s.NoAutoInject || s.Model != "Gemma" || s.Seed != 7 {
		t.Errorf("start config not absorbed: %+v", s)
	}
	// Frame 0: position, target, the write op.
	if frames[0].Pos != [2]int{2, 1} || frames[0].Target != [2]int{13, 7} || !frames[0].HasTarget {
		t.Errorf("frame0 world wrong: %+v", frames[0])
	}
	if len(frames[0].Mem) != 1 || frames[0].Mem[0].Kind != "write" || frames[0].Mem[0].Detail != "PIN is 0544" {
		t.Errorf("frame0 should recover one write with its note, got %+v", frames[0].Mem)
	}
	// Frame 1 omits target in its world block — it must carry forward from frame 0.
	if frames[1].Target != [2]int{13, 7} || !frames[1].HasTarget {
		t.Errorf("target should carry forward, got %+v", frames[1].Target)
	}
	if len(frames[1].Mem) != 1 || frames[1].Mem[0].Kind != "read" || frames[1].Mem[0].Detail != "PIN" {
		t.Errorf("frame1 should recover one read with its query, got %+v", frames[1].Mem)
	}
	// Frame 2: carrying the key.
	if !frames[2].HasKey {
		t.Errorf("frame2 should show has_key")
	}
	// Cumulative projection + lazy signal: a write, a read, and (lazy) zero auto-surfaces.
	if s.Writes != 1 || s.Reads != 1 || s.Surfaces != 0 {
		t.Errorf("tallies wrong: writes=%d reads=%d surfaces=%d", s.Writes, s.Reads, s.Surfaces)
	}
	if !s.Ended || s.EndNote != "done" || !s.Reached {
		t.Errorf("end/trial not absorbed: %+v", s)
	}
}

// Auto-surfaced recalls (ambient mode) are recovered as "surface" events — the
// contrast with the lazy run above is the visible lazy-vs-ambient signal.
func TestState_AmbientSurface(t *testing.T) {
	s := NewState()
	line := `{"event":"turn","turn":5,"world":{"pos":[1,1],"energy":20},"percept":{"recalled":["device-message","goal"]},"acts":[{"tool":"move","args":{"direction":"north"}}]}`
	f, ok, err := s.Apply([]byte(line))
	if err != nil || !ok {
		t.Fatalf("Apply: ok=%v err=%v", ok, err)
	}
	if s.Surfaces != 2 || len(f.Recalled) != 2 {
		t.Errorf("want 2 auto-surfaced recalls, got surfaces=%d recalled=%v", s.Surfaces, f.Recalled)
	}
	if len(f.Mem) != 2 || f.Mem[0].Kind != "surface" {
		t.Errorf("surfaces should appear as mem events, got %+v", f.Mem)
	}
}
