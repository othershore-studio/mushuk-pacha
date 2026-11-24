// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package khipu_test

import (
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/khipu"
)

func TestRemember_And_Get(t *testing.T) {
	s := khipu.New()
	n, existed := s.Remember(1, "the tall stone", "a tall stone at the crossing", []string{"place", "landmark"})
	if existed {
		t.Error("first remember should not report an existing node")
	}
	if n.Salience != 1.0 || n.CreatedTurn != 1 || n.UpdatedTurn != 1 || n.LastReadTurn != 1 {
		t.Errorf("new node timestamps/salience wrong: %+v", n)
	}
	got, ok := s.Get("the tall stone")
	if !ok || got.Description != "a tall stone at the crossing" || len(got.Tags) != 2 {
		t.Errorf("get = %+v, %v", got, ok)
	}
}

// Remember on an existing name upserts, keeps CreatedTurn, and RESTORES salience
// (the deliberate inverse of forget).
func TestRemember_UpsertRestoresSalience(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "x", "first", []string{"a"})
	_ = s.Forget(2, "x") // suppress it
	if g, _ := s.Get("x"); g.Salience >= 1.0 {
		t.Fatalf("forget should have lowered salience, got %v", g.Salience)
	}
	_, existed := s.Remember(5, "x", "second", []string{"b"})
	if !existed {
		t.Error("re-remember should report the existing node")
	}
	g, _ := s.Get("x")
	if g.Salience != 1.0 {
		t.Errorf("upsert should restore salience to 1.0, got %v", g.Salience)
	}
	if g.Description != "second" || g.CreatedTurn != 1 || g.UpdatedTurn != 5 {
		t.Errorf("upsert fields wrong: %+v", g)
	}
}

func TestRetag(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "hill", "higher ground", []string{"place"})
	if err := s.Retag(3, "hill", []string{"near:stone", "place"}, []string{"gone"}); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Get("hill")
	want := map[string]bool{"place": true, "near:stone": true}
	if len(g.Tags) != 2 || !want[g.Tags[0]] || !want[g.Tags[1]] {
		t.Errorf("tags = %v, want place + near:stone (deduped)", g.Tags)
	}
	if g.UpdatedTurn != 3 {
		t.Errorf("retag should bump UpdatedTurn, got %d", g.UpdatedTurn)
	}
	if err := s.Retag(3, "nope", []string{"x"}, nil); err == nil {
		t.Error("retag of unknown node should error")
	}
}

// Forget SUPPRESSES: salience drops, floors at ε (never 0), the node still
// exists, and a strong enough cue can still find it.
func TestForget_SuppressesNeverDeletes(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "the dark passage", "a narrow way", []string{"passage", "dark"})
	for i := 0; i < 20; i++ {
		if err := s.Forget(i+2, "the dark passage"); err != nil {
			t.Fatal(err)
		}
	}
	g, ok := s.Get("the dark passage")
	if !ok {
		t.Fatal("forget must never delete the node")
	}
	if g.Salience <= 0 {
		t.Errorf("salience floored above 0, got %v", g.Salience)
	}
	// Still retrievable by a matching cue (suppressed, not gone).
	if hits := s.Query("passage", 3); len(hits) != 1 {
		t.Errorf("a suppressed memory should still be retrievable by a direct cue, got %d", len(hits))
	}
}

// Retrieval ranks by overlap × salience: a suppressed node ranks below an
// equally-matching fresh one.
func TestQuery_ScoreOrdering(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "stone one", "a stone", []string{"stone"})
	s.Remember(1, "stone two", "another stone", []string{"stone"})
	_ = s.Forget(2, "stone two") // suppress the second
	hits := s.Query("stone", 2)
	if len(hits) != 2 || hits[0].Name != "stone one" {
		t.Errorf("fresh node should rank first, got %+v", hits)
	}
}

func TestQuery_NoMatchNoResults(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "water", "the sea", []string{"wet"})
	if hits := s.Query("mountain", 3); len(hits) != 0 {
		t.Errorf("no-overlap cue should return nothing, got %+v", hits)
	}
}

// Surface returns up-to-(n-1) closest + 1 dialed-random; it is deterministic for
// a given rng, and the random pick can be a node the cue does NOT match (the
// involuntary intrusion / return-of-the-repressed).
func TestSurface_DialedNoiseCanIntrude(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "the stone", "a tall stone", []string{"stone", "landmark"})
	s.Remember(1, "the hidden thing", "something set aside", []string{"secret"})
	_ = s.Forget(2, "the hidden thing")

	// Determinism: same seed → same surfaced set.
	a := s.Surface("stone", 2, rand.New(rand.NewSource(1)))
	b := s.Surface("stone", 2, rand.New(rand.NewSource(1)))
	if len(a) != len(b) {
		t.Fatalf("surface not deterministic: %d vs %d", len(a), len(b))
	}
	// Across seeds, the unrelated suppressed node should intrude at least once in
	// the dialed-random slot.
	intruded := false
	for seed := int64(0); seed < 30; seed++ {
		for _, nd := range s.Surface("stone", 2, rand.New(rand.NewSource(seed))) {
			if nd.Name == "the hidden thing" {
				intruded = true
			}
		}
	}
	if !intruded {
		t.Error("the dialed-random slot never surfaced the suppressed/unrelated memory (return-of-the-repressed)")
	}
}

func TestTouch_StampsLastRead(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "x", "d", []string{"t"})
	s.Touch(9, "x")
	if g, _ := s.Get("x"); g.LastReadTurn != 9 {
		t.Errorf("last_read = %d, want 9", g.LastReadTurn)
	}
}

// Ablate is the experimenter's hard delete (not an agent capability).
func TestAblate(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "doomed", "to be deleted", nil)
	if !s.Ablate("doomed") {
		t.Error("ablate should report success")
	}
	if _, ok := s.Get("doomed"); ok {
		t.Error("ablate must hard-delete")
	}
	if s.Ablate("doomed") {
		t.Error("ablating a missing node should report false")
	}
}

func TestSaveLoad_RoundTrip(t *testing.T) {
	s := khipu.New()
	s.Remember(1, "a", "first", []string{"x", "y"})
	s.Remember(2, "b", "second", []string{"z"})
	_ = s.Forget(3, "b")
	path := filepath.Join(t.TempDir(), "khipu.json")
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	s2, err := khipu.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := s.All(), s2.All(); len(a) != len(b) {
		t.Fatalf("round-trip count %d != %d", len(a), len(b))
	}
	gb, _ := s2.Get("b")
	if gb.Salience >= 1.0 {
		t.Errorf("loaded node should keep its suppressed salience, got %v", gb.Salience)
	}
}
