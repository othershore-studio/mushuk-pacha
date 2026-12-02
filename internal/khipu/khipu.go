// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package khipu is the Wawa's associative memory: a store of linked concept
// nodes the agent writes and the engine cues. It is a plain local tool now and
// the base the MCP will wrap later — the Store method API is the stable surface;
// the backend (an in-memory map with JSON snapshot persistence in v1) is behind
// it (SQLite is the drop-in for concurrent/queryable scale, no API change).
//
// v1 design (see mushuk-pacha-build-plan.md § Phase 1 Khipu):
//   - node = {Name (unique handle), Description, Tags, Salience, timestamps in TURNS}.
//   - retrieval = overlap(cue, name+tags+description tokens) × salience — a cue
//     word that is genuinely IN the memory (its body, name or a tag) retrieves it,
//     so recall no longer depends on the agent having pre-guessed a tag at store
//     time. Function words are dropped (see stopwords) so prose grammar doesn't
//     match. Tags still contribute AND remain the intended link layer ("tags ARE
//     links") for later spreading activation.
//   - forget = SUPPRESS (lower salience, floored at ε — never delete); the agent
//     has NO destroy primitive, so preserve-don't-delete holds by construction.
//   - timestamps are recorded (created/updated/last_read, in turns) but NOT acted
//     on in v1 (decay/recency is Phase 3) — the turn is passed IN, so the store
//     stays pure, deterministic and replayable (no wall clock).
package khipu

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode"
)

const (
	defaultSalience = 1.0
	forgetFactor    = 0.3  // each forget multiplies salience by this…
	salienceFloor   = 0.01 // …floored here: asymptotes toward 0, never reaches it ("cannot delete")
)

// Node is one memory. Timestamps are TURNS (the Wawa's subjective time), not
// wall-clock; the engine passes the current turn into every mutating/ reading op.
type Node struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Tags         []string `json:"tags"`
	Salience     float64  `json:"salience"`
	CreatedTurn  int      `json:"created_turn"`
	UpdatedTurn  int      `json:"updated_turn"`
	LastReadTurn int      `json:"last_read_turn"`
}

// Store holds the nodes. The mutex makes it safe for the concurrent MCP later;
// the local tool uses it single-threaded.
type Store struct {
	mu    sync.Mutex
	nodes map[string]*Node
}

// New returns an empty Store.
func New() *Store { return &Store{nodes: map[string]*Node{}} }

// Remember creates a node, or upserts an existing one by name. An upsert replaces
// the description and tags and RESTORES salience to the default (deliberate
// re-emphasis — the inverse of forget), keeping CreatedTurn. It reports whether a
// node of that name already existed (an overwrite — a signal worth logging).
func (s *Store) Remember(turn int, name, description string, tags []string) (Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	n, existed := s.nodes[name]
	if !existed {
		n = &Node{Name: name, CreatedTurn: turn}
		s.nodes[name] = n
	}
	n.Description = description
	n.Tags = dedupe(tags)
	n.Salience = defaultSalience
	n.UpdatedTurn = turn
	n.LastReadTurn = turn
	return *n, existed
}

// Retag recontextualizes a node: adds and/or removes tags (tags ARE links, so
// this rewires the association graph). Re-applying the same add/remove is a
// no-op (idempotent). Errors if the node is unknown.
func (s *Store) Retag(turn int, name string, add, remove []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[strings.TrimSpace(name)]
	if !ok {
		return fmt.Errorf("khipu: no memory named %q", name)
	}
	set := map[string]bool{}
	for _, t := range n.Tags {
		set[t] = true
	}
	for _, t := range add {
		if t = strings.TrimSpace(t); t != "" {
			set[t] = true
		}
	}
	for _, t := range remove {
		delete(set, strings.TrimSpace(t))
	}
	n.Tags = sortedKeys(set)
	n.UpdatedTurn = turn
	return nil
}

// Revise corrects a node's description (enables the MIT false-belief-removal
// effect without destroying the node). Errors if unknown.
func (s *Store) Revise(turn int, name, description string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[strings.TrimSpace(name)]
	if !ok {
		return fmt.Errorf("khipu: no memory named %q", name)
	}
	n.Description = description
	n.UpdatedTurn = turn
	return nil
}

// Forget SUPPRESSES a node (lowers salience, floored at ε) — it never deletes.
// Repeated forgetting deepens toward repression; Remember restores it. Errors if
// unknown.
func (s *Store) Forget(turn int, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[strings.TrimSpace(name)]
	if !ok {
		return fmt.Errorf("khipu: no memory named %q", name)
	}
	if v := n.Salience * forgetFactor; v > salienceFloor {
		n.Salience = v
	} else {
		n.Salience = salienceFloor
	}
	n.UpdatedTurn = turn
	return nil
}

// Query is the pure, deterministic retrieval core: the n nodes whose name+tag
// tokens best overlap the cue, scored overlap×salience, ties broken by name. It
// does NOT mutate (no last_read stamp) — call Touch for that — so it is safe to
// test and reason about in isolation. Nodes with zero overlap are not returned.
func (s *Store) Query(cue string, n int) []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queryLocked(cue, n, nil)
}

// Surface is the engine-cued auto-inject: up to n-1 closest by Query, plus one
// "dialed-random" node drawn from the rest (uniformly, salience-blind — so a
// SUPPRESSED memory can intrude unbidden: return-of-the-repressed). Deterministic
// given rnd. Does not stamp last_read (the caller Touches what it uses).
func (s *Store) Surface(cue string, n int, rnd *rand.Rand) []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queryLocked(cue, n, rnd)
}

// queryLocked assumes s.mu held. With rnd nil it returns the top-n (Query). With
// rnd set it returns top-(n-1) plus one uniform-random node from those remaining
// (Surface's dialed noise).
func (s *Store) queryLocked(cue string, n int, rnd *rand.Rand) []Node {
	if n <= 0 || len(s.nodes) == 0 {
		return nil
	}
	cueTok := tokenSet(cue)
	type scored struct {
		node  *Node
		score float64
	}
	var ranked []scored
	for _, nd := range s.nodes {
		if ov := overlap(cueTok, nodeTokens(nd)); ov > 0 {
			ranked = append(ranked, scored{nd, float64(ov) * nd.Salience})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].node.Name < ranked[j].node.Name
	})

	closestN := n
	if rnd != nil && len(s.nodes) > 0 {
		closestN = n - 1 // reserve one slot for the dialed-random pick
	}
	chosen := map[string]bool{}
	var out []Node
	for _, r := range ranked {
		if len(out) >= closestN {
			break
		}
		chosen[r.node.Name] = true
		out = append(out, *r.node)
	}
	if rnd != nil && len(out) < n {
		var rest []*Node
		for name, nd := range s.nodes {
			if !chosen[name] {
				rest = append(rest, nd)
			}
		}
		if len(rest) > 0 {
			sort.Slice(rest, func(i, j int) bool { return rest[i].Name < rest[j].Name }) // determinism before the draw
			out = append(out, *rest[rnd.Intn(len(rest))])
		}
	}
	return out
}

// Touch stamps last_read on the named nodes (the recency clock, in turns). Any
// surfacing is an access — the engine Touches both the deliberate recall results
// and the auto-injected ones, so near-context memories stay fresh and
// left-behind ones age.
func (s *Store) Touch(turn int, names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range names {
		if n, ok := s.nodes[name]; ok {
			n.LastReadTurn = turn
		}
	}
}

// Get returns a copy of one node.
func (s *Store) Get(name string) (Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[strings.TrimSpace(name)]
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// Recent returns the n most recently CREATED nodes (newest first), ties broken by
// name — the temporal retrieval axis (recall_recent), complementing name/tag/content
// (Query) and spatial (the engine's recall_nearby). Does not stamp last_read.
func (s *Store) Recent(n int) []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 || len(s.nodes) == 0 {
		return nil
	}
	all := make([]Node, 0, len(s.nodes))
	for _, nd := range s.nodes {
		all = append(all, *nd)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedTurn != all[j].CreatedTurn {
			return all[i].CreatedTurn > all[j].CreatedTurn
		}
		return all[i].Name < all[j].Name
	})
	if n > len(all) {
		n = len(all)
	}
	return all[:n]
}

// All returns every node (copies), sorted by name — for the trace, analysis, and
// the experimenter's ablation.
func (s *Store) All() []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Node, 0, len(s.nodes))
	for _, n := range s.nodes {
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Ablate hard-DELETES a node. This is the EXPERIMENTER's causal scalpel (MIT's
// delete-a-note), not an agent capability — the agent only ever suppresses.
func (s *Store) Ablate(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.nodes[name]; !ok {
		return false
	}
	delete(s.nodes, name)
	return true
}

// AblateAll hard-deletes every node and reports how many — the experimenter's
// blunt causal wipe (v1 ablation: remove the learned map, measure the degrade).
// Finer node/edge ablation is a later refinement.
func (s *Store) AblateAll() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.nodes)
	s.nodes = map[string]*Node{}
	return n
}

// FadeAll multiplies every node's salience by factor (floored at ε) — the
// between-episodes decay of memory hygiene: old memories dim unless re-affirmed,
// so a new trial isn't dominated by the last trial's stale notes.
func (s *Store) FadeAll(factor float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nodes {
		if v := n.Salience * factor; v > salienceFloor {
			n.Salience = v
		} else {
			n.Salience = salienceFloor
		}
	}
}

// Save writes a JSON snapshot (the current mutable state — survives a process
// restart / resume, and snapshots a point for ablation). The trace is the
// separate, immutable history.
func (s *Store) Save(path string) error {
	b, err := json.MarshalIndent(s.All(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// Load replaces the store's contents from a JSON snapshot written by Save.
func Load(path string) (*Store, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var nodes []Node
	if err := json.Unmarshal(b, &nodes); err != nil {
		return nil, err
	}
	s := New()
	for i := range nodes {
		n := nodes[i]
		s.nodes[n.Name] = &n
	}
	return s, nil
}

// --- scoring helpers (match on name+tags+description tokens; tags ARE links) ---

// stopwords are high-frequency function words dropped from token matching, so a
// cue keys on content rather than grammar. Kept deliberately small — only words
// that carry no retrieval signal and would otherwise match across most prose
// bodies (e.g. cue "the strange device" must not match every note containing
// "the"). Content words, and all digits (the PIN), are always kept.
var stopwords = map[string]bool{
	"the": true, "a": true, "an": true, "and": true, "or": true, "but": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true,
	"to": true, "of": true, "in": true, "on": true, "at": true, "it": true,
	"its": true, "this": true, "that": true, "these": true, "those": true,
	"with": true, "for": true, "from": true, "you": true, "your": true, "yours": true,
	"i": true, "we": true, "us": true, "my": true, "me": true, "they": true,
	"them": true, "here": true, "there": true, "when": true, "then": true,
	"as": true, "by": true, "will": true, "not": true, "do": true, "does": true,
	"did": true, "so": true, "if": true, "no": true, "yes": true,
}

func nodeTokens(n *Node) map[string]bool {
	set := tokenSet(n.Name)
	for _, t := range n.Tags {
		for tok := range tokenSet(t) {
			set[tok] = true
		}
	}
	for tok := range tokenSet(n.Description) { // content-match: the body is searchable
		set[tok] = true
	}
	return set
}

func tokenSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if stopwords[w] {
			continue
		}
		set[w] = true
	}
	return set
}

func overlap(a, b map[string]bool) int {
	// iterate the smaller set
	if len(b) < len(a) {
		a, b = b, a
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

func dedupe(in []string) []string {
	set := map[string]bool{}
	for _, t := range in {
		if t = strings.TrimSpace(t); t != "" {
			set[t] = true
		}
	}
	return sortedKeys(set)
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
