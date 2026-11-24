// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package khipu_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/othershore-studio/mushuk-pacha/internal/khipu"
)

func toolByName(ts []khipu.Tool, name string) (khipu.Tool, bool) {
	for _, t := range ts {
		if t.Name == name {
			return t, true
		}
	}
	return khipu.Tool{}, false
}

// The five verbs are exposed as tools, and invoking them drives the store.
func TestTools_Dispatch(t *testing.T) {
	s := khipu.New()
	tools := khipu.Tools(s)
	if len(tools) != 5 {
		t.Fatalf("want 5 tools, got %d", len(tools))
	}

	remember, _ := toolByName(tools, "remember")
	if _, err := remember.Invoke(1, json.RawMessage(`{"name":"the stone","description":"a tall stone","tags":["place","stone"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("the stone"); !ok {
		t.Fatal("remember tool did not store the node")
	}

	recall, _ := toolByName(tools, "recall")
	out, err := recall.Invoke(2, json.RawMessage(`{"query":"stone"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a tall stone") {
		t.Errorf("recall did not surface the memory: %q", out)
	}
	if g, _ := s.Get("the stone"); g.LastReadTurn != 2 {
		t.Errorf("recall should stamp last_read (turn 2), got %d", g.LastReadTurn)
	}

	retag, _ := toolByName(tools, "retag")
	if _, err := retag.Invoke(3, json.RawMessage(`{"name":"the stone","add":["near:hill"]}`)); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get("the stone"); len(g.Tags) != 3 {
		t.Errorf("retag add failed: %v", g.Tags)
	}

	forget, _ := toolByName(tools, "forget")
	if _, err := forget.Invoke(4, json.RawMessage(`{"name":"the stone"}`)); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Get("the stone"); g.Salience >= 1.0 {
		t.Errorf("forget tool did not suppress: salience %v", g.Salience)
	}

	// A verb on a missing node surfaces the error (the loop will tag it).
	if _, err := retag.Invoke(5, json.RawMessage(`{"name":"ghost","add":["x"]}`)); err == nil {
		t.Error("retag of a missing node should error")
	}
}

// Every tool carries a title and all four MCP hints explicitly, and the results
// are agent-facing neutral text — the base the MCP inherits (mcp-server-standard).
func TestTools_MetadataComplete(t *testing.T) {
	for _, tl := range khipu.Tools(khipu.New()) {
		if tl.Title == "" {
			t.Errorf("tool %q: missing Title", tl.Name)
		}
		if tl.Description == "" {
			t.Errorf("tool %q: missing Description", tl.Name)
		}
		if len(tl.Schema) == 0 || !json.Valid(tl.Schema) {
			t.Errorf("tool %q: missing/invalid JSON schema", tl.Name)
		}
		// Every Khipu verb is non-destructive: the agent has no destroy primitive.
		if tl.Destructive {
			t.Errorf("tool %q: Destructive must be false (the agent cannot destroy — forget suppresses)", tl.Name)
		}
		// All are local (no outside systems).
		if tl.OpenWorld {
			t.Errorf("tool %q: OpenWorld must be false (local store)", tl.Name)
		}
	}
}
