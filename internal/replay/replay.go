// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package replay reconstructs a run's state from its append-only logs — the pure,
// renderer-agnostic core behind any viewer (terminal, desktop, web). It reads the
// SAME trace.jsonl the engine writes, so a live run and a finished one project
// identically; the only difference is whether the file is still growing.
//
// Crucially the Khipu is NOT read from khipu.json (which the engine snapshots only
// at run end): it is rebuilt by folding the memory operations (remember_here /
// save_item_info / set_goal writes, recall / recall_nearby reads, and the engine's
// auto-surfaced recalls) that already appear in the trace every turn. That is what
// lets a viewer follow a live run without ever touching the writer's files beyond
// reading them.
package replay

import "encoding/json"

// Act is one tool the Wawa used this turn (mirrors the trace's actRecord).
type Act struct {
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Result string          `json:"result"`
	Flag   string          `json:"flag"`
}

// MemEvent is one memory operation recovered from the trace — the stream the viewer
// folds to reconstruct the Khipu live. Kind is "write" (the Wawa stored something),
// "read" (it deliberately recalled), or "surface" (the engine auto-injected a node;
// absent under -no-auto-inject — which is exactly the lazy-vs-ambient signal, visible).
type MemEvent struct {
	Turn   int
	Kind   string
	Tool   string
	Detail string // the note/goal written, or the recall query, or the surfaced node name
}

// Frame is the reconstructed state AT one turn: the agent's ground truth plus what
// it thought and did and remembered. A renderer consumes a stream of these.
type Frame struct {
	Turn      int
	Pos       [2]int
	Target    [2]int
	HasTarget bool
	Energy    int
	HasKey    bool
	AtTarget  bool
	Thought   string // the model's reasoning this turn (joined in from raw.jsonl by the caller)
	Acts      []Act
	Recalled  []string   // node names auto-surfaced this turn (ambient only)
	Mem       []MemEvent // memory events this turn
}

// State is the running projection: config, the carried-forward target, the path so
// far, cumulative memory tallies, and end-of-run facts. One State per run.
type State struct {
	Model        string
	Seed         int64
	NoAutoInject bool
	Target       [2]int
	HasTarget    bool
	Path         [][2]int

	Writes   int
	Reads    int
	Surfaces int
	Notes    map[string]int // best-effort: known written note/goal text -> turn written
	Events   []MemEvent     // full memory history (the reconstructed Khipu activity)

	Ended   bool
	EndNote string
	Reached bool
}

// NewState returns an empty projection ready to Apply trace lines.
func NewState() *State { return &State{Notes: map[string]int{}} }

var writeTools = map[string]bool{"remember_here": true, "save_item_info": true, "set_goal": true}
var readTools = map[string]bool{"recall": true, "recall_nearby": true}

// argField pulls the first matching string field from a tool's JSON args, falling
// back to any string value — enough to show WHAT was written/queried without
// re-implementing the engine's node-naming.
func argField(raw json.RawMessage, keys ...string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	for _, v := range m {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

type traceLine struct {
	Turn    int    `json:"turn"`
	Event   string `json:"event"`
	Note    string `json:"note"`
	World   *struct {
		Pos      [2]int  `json:"pos"`
		Target   *[2]int `json:"target"`
		AtTarget bool    `json:"at_target"`
		Energy   int     `json:"energy"`
		HasKey   bool    `json:"has_key"`
	} `json:"world"`
	Percept *struct {
		Recalled []string `json:"recalled"`
	} `json:"percept"`
	Acts   []Act `json:"acts"`
	Config *struct {
		Model        string `json:"model"`
		Seed         int64  `json:"seed"`
		NoAutoInject bool   `json:"no_auto_inject"`
	} `json:"config"`
	Trial *struct {
		Reached bool `json:"reached"`
	} `json:"trial"`
}

// Apply ingests one trace.jsonl line, updating State. It returns a Frame with ok=true
// only for "turn" events; start/trial/end update State and return ok=false. A line
// that doesn't parse returns an error and leaves State untouched (robust to a partial
// read — though the caller should only hand Apply newline-terminated lines).
func (s *State) Apply(line []byte) (Frame, bool, error) {
	var t traceLine
	if err := json.Unmarshal(line, &t); err != nil {
		return Frame{}, false, err
	}
	switch t.Event {
	case "start":
		if t.Config != nil {
			s.Model, s.Seed, s.NoAutoInject = t.Config.Model, t.Config.Seed, t.Config.NoAutoInject
		}
	case "trial":
		if t.Trial != nil {
			s.Reached = t.Trial.Reached
		}
	case "end":
		s.Ended, s.EndNote = true, t.Note
	case "turn":
		f := Frame{Turn: t.Turn}
		if t.World != nil {
			f.Pos, f.Energy, f.HasKey, f.AtTarget = t.World.Pos, t.World.Energy, t.World.HasKey, t.World.AtTarget
			if t.World.Target != nil {
				s.Target, s.HasTarget = *t.World.Target, true
			}
			s.Path = append(s.Path, t.World.Pos)
		}
		f.Target, f.HasTarget = s.Target, s.HasTarget
		if t.Percept != nil {
			for _, n := range t.Percept.Recalled {
				ev := MemEvent{Turn: t.Turn, Kind: "surface", Tool: "auto", Detail: n}
				f.Mem = append(f.Mem, ev)
				s.Events = append(s.Events, ev)
				s.Surfaces++
			}
			f.Recalled = t.Percept.Recalled
		}
		for _, a := range t.Acts {
			f.Acts = append(f.Acts, a)
			switch {
			case writeTools[a.Tool]:
				d := argField(a.Args, "note", "goal", "info", "text")
				ev := MemEvent{Turn: t.Turn, Kind: "write", Tool: a.Tool, Detail: d}
				f.Mem = append(f.Mem, ev)
				s.Events = append(s.Events, ev)
				s.Writes++
				if d != "" {
					s.Notes[d] = t.Turn
				}
			case readTools[a.Tool]:
				ev := MemEvent{Turn: t.Turn, Kind: "read", Tool: a.Tool, Detail: argField(a.Args, "query")}
				f.Mem = append(f.Mem, ev)
				s.Events = append(s.Events, ev)
				s.Reads++
			}
		}
		return f, true, nil
	}
	return Frame{}, false, nil
}
