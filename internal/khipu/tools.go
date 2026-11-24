// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package khipu

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Tool is a transport-neutral descriptor for one Khipu verb: the agent-facing
// name + JSON-schema the model calls it by, the full MCP annotation set, and a
// handler. The loop adapts this to the llama.cpp-native tool format; the future
// MCP server adapts the same descriptors to MCP tools — so the metadata is
// authored ONCE here and both surfaces inherit it (per the MCP-server-standard:
// title + all four hints, explicit).
//
// Note on the hints: every Khipu verb is Destructive=false, because the agent
// has NO destroy primitive — forget suppresses, nothing deletes, and every op is
// trace-logged and recoverable. Only the experimenter's Ablate (not a Tool)
// removes. This is the preserve-don't-delete ethic reflected in the metadata.
type Tool struct {
	Name        string
	Title       string
	Description string          // agent-facing, neutral English
	Schema      json.RawMessage // JSON Schema for the arguments
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	OpenWorld   bool
	// Invoke runs the verb for the given turn with the raw JSON arguments and
	// returns a neutral, agent-facing result string (the observation fed back to
	// the model).
	Invoke func(turn int, args json.RawMessage) (string, error)
}

// Tools returns the five agent-callable Khipu verbs bound to s. (Surface — the
// engine-cued auto-inject — is NOT a tool; the loop calls Store.Surface itself.)
func Tools(s *Store) []Tool {
	return []Tool{
		{
			Name:  "remember", Title: "Remember",
			Description: "Keep a note in memory under a short name, with a description and tags. Reusing a name updates that note.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"name":{"type":"string","description":"a short, unique handle for this memory"},` +
				`"description":{"type":"string","description":"what to remember"},` +
				`"tags":{"type":"array","items":{"type":"string"},"description":"words that link it to related memories"}` +
				`},"required":["name","description"]}`),
			ReadOnly: false, Destructive: false, Idempotent: false, OpenWorld: false,
			Invoke: func(turn int, args json.RawMessage) (string, error) {
				var a struct {
					Name, Description string
					Tags              []string
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				if strings.TrimSpace(a.Name) == "" {
					return "", fmt.Errorf("remember: name is required")
				}
				_, existed := s.Remember(turn, a.Name, a.Description, a.Tags)
				if existed {
					return "updated your note on " + a.Name, nil
				}
				return "remembered " + a.Name, nil
			},
		},
		{
			Name:  "recall", Title: "Recall",
			Description: "Bring to mind the memories most related to a cue.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"query":{"type":"string","description":"what to recall"},` +
				`"limit":{"type":"integer","description":"how many memories (default 3)"}` +
				`},"required":["query"]}`),
			// recall reads AND stamps last_read (recency) → not strictly read-only.
			ReadOnly: false, Destructive: false, Idempotent: false, OpenWorld: false,
			Invoke: func(turn int, args json.RawMessage) (string, error) {
				var a struct {
					Query string
					Limit int
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				n := a.Limit
				if n <= 0 {
					n = 3
				}
				hits := s.Query(a.Query, n)
				if len(hits) == 0 {
					return "nothing comes to mind about that", nil
				}
				names := make([]string, 0, len(hits))
				var b strings.Builder
				b.WriteString("you recall:")
				for _, h := range hits {
					b.WriteString("\n  - " + h.Description)
					names = append(names, h.Name)
				}
				s.Touch(turn, names...)
				return b.String(), nil
			},
		},
		{
			Name:  "retag", Title: "Retag",
			Description: "Change how a memory connects to others: add or remove its tags.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"name":{"type":"string","description":"the memory to retag"},` +
				`"add":{"type":"array","items":{"type":"string"}},` +
				`"remove":{"type":"array","items":{"type":"string"}}` +
				`},"required":["name"]}`),
			ReadOnly: false, Destructive: false, Idempotent: true, OpenWorld: false,
			Invoke: func(turn int, args json.RawMessage) (string, error) {
				var a struct {
					Name          string
					Add, Remove   []string
				}
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				if err := s.Retag(turn, a.Name, a.Add, a.Remove); err != nil {
					return "", err
				}
				return "rethought how " + a.Name + " connects", nil
			},
		},
		{
			Name:  "revise", Title: "Revise",
			Description: "Correct what a memory says.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"name":{"type":"string"},` +
				`"description":{"type":"string","description":"the corrected memory"}` +
				`},"required":["name","description"]}`),
			ReadOnly: false, Destructive: false, Idempotent: true, OpenWorld: false,
			Invoke: func(turn int, args json.RawMessage) (string, error) {
				var a struct{ Name, Description string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				if err := s.Revise(turn, a.Name, a.Description); err != nil {
					return "", err
				}
				return "corrected your note on " + a.Name, nil
			},
		},
		{
			Name:  "forget", Title: "Forget",
			Description: "Let a memory fade, so it is less likely to come to mind. It is never erased.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"name":{"type":"string"}` +
				`},"required":["name"]}`),
			ReadOnly: false, Destructive: false, Idempotent: false, OpenWorld: false,
			Invoke: func(turn int, args json.RawMessage) (string, error) {
				var a struct{ Name string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				if err := s.Forget(turn, a.Name); err != nil {
					return "", err
				}
				return "you think less about " + a.Name, nil
			},
		},
	}
}
