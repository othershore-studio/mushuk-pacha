// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// cmdView renders a run directory (trace.jsonl + raw.jsonl + khipu.json) as a readable
// digest — because hand-parsing JSONL is no fun. Usage: mushuk view <rundir>
func cmdView(dir string) error {
	tr, err := os.Open(filepath.Join(dir, "trace.jsonl"))
	if err != nil {
		return fmt.Errorf("open trace: %w", err)
	}
	defer tr.Close()

	reasoning := loadReasoning(filepath.Join(dir, "raw.jsonl")) // turn -> last non-empty reasoning

	fmt.Printf("═══ %s ═══\n", dir)
	sc := bufio.NewScanner(tr)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var e vTrace
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch e.Event {
		case "start":
			if e.Config != nil {
				c := e.Config
				think := c.Thinking
				if think == "" {
					think = "default"
				}
				effort := c.Effort
				if effort == "" {
					effort = "unset"
				}
				mem := ""
				if c.NoAutoInject {
					mem = " mem=lazy(no-auto-inject)"
				}
				if c.Assert != "" {
					mem += " assert=" + c.Assert
				}
				fmt.Printf("model=%s seed=%d temp=%.2f n_ctx=%d  trials=%d max_turns=%d khipu_off=%v think=%s effort=%s%s\n\n",
					c.Model, c.Seed, c.Temp, c.NCtx, c.Trials, c.MaxTurns, c.KhipuOff, think, effort, mem)
			}
		case "turn":
			pos := "?"
			tags := ""
			if e.World != nil {
				pos = fmt.Sprintf("[%d,%d]", e.World.Pos[0], e.World.Pos[1])
				tags = fmt.Sprintf("e=%d", e.World.Energy)
				if e.World.HasKey {
					tags += " KEY"
				}
				if e.World.AtTarget {
					tags += " @target"
				}
			}
			fmt.Printf("t%-3d %-8s %s\n", e.Turn, pos, tags)
			for _, a := range e.Acts {
				args := strings.TrimSpace(string(a.Args))
				if args == "{}" || args == "null" {
					args = ""
				}
				line := "    " + a.Tool
				if args != "" {
					line += " " + args
				}
				if a.Flag != "" {
					line += "  [" + a.Flag + "]"
				}
				fmt.Println(line)
				if r := strings.TrimSpace(a.Result); r != "" {
					fmt.Printf("      → %s\n", trimOneLine(r, 100))
				}
			}
			if rsn := reasoning[e.Turn]; rsn != "" {
				fmt.Printf("    ~ %s\n", trimOneLine(rsn, 140))
			}
		case "trial":
			if e.Trial != nil {
				t := e.Trial
				mark := "✓ reached"
				if !t.Reached {
					mark = "✗ not reached"
				}
				extra := ""
				if t.KeyTurn > 0 {
					extra = fmt.Sprintf(" key@%d", t.KeyTurn)
				}
				fmt.Printf("★ trial %d: %s in %d turns, revisit %.0f%%%s\n", t.N, mark, t.Turns, 100*t.RevisitRate, extra)
			}
		case "end":
			fmt.Printf("— end: %s —\n", e.Note)
		case "ablation":
			fmt.Printf("✂ %s\n", e.Note)
		}
	}

	printKhipu(filepath.Join(dir, "khipu.json"))
	return nil
}

type vTrace struct {
	Turn  int    `json:"turn"`
	Event string `json:"event"`
	Note  string `json:"note"`
	World *struct {
		Pos      [2]int `json:"pos"`
		Energy   int    `json:"energy"`
		AtTarget bool   `json:"at_target"`
		HasKey   bool   `json:"has_key"`
	} `json:"world"`
	Acts []struct {
		Tool   string          `json:"tool"`
		Args   json.RawMessage `json:"args"`
		Result string          `json:"result"`
		Flag   string          `json:"flag"`
	} `json:"acts"`
	Trial *struct {
		N           int     `json:"n"`
		Turns       int     `json:"turns"`
		Reached     bool    `json:"reached"`
		RevisitRate float64 `json:"revisit_rate"`
		KeyTurn     int     `json:"key_turn"`
	} `json:"trial"`
	Config *struct {
		Model    string  `json:"model"`
		Seed     int64   `json:"seed"`
		Temp     float64 `json:"temp"`
		NCtx     int     `json:"n_ctx"`
		Trials   int     `json:"trials"`
		MaxTurns int     `json:"max_turns"`
		KhipuOff     bool    `json:"khipu_off"`
		NoAutoInject bool    `json:"no_auto_inject"`
		Assert       string  `json:"assert"`
		Thinking string  `json:"thinking"`
		Effort   string  `json:"effort"`
	} `json:"config"`
}

// loadReasoning maps each turn to its last non-empty reasoning string from raw.jsonl.
func loadReasoning(path string) map[int]string {
	out := map[int]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var e struct {
			Turn     int `json:"turn"`
			Response struct {
				Reasoning string `json:"reasoning"`
				Content   string `json:"content"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		r := strings.TrimSpace(e.Response.Reasoning)
		if r == "" {
			r = strings.TrimSpace(e.Response.Content)
		}
		if r != "" {
			out[e.Turn] = r
		}
	}
	return out
}

type vNode struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Salience    float64  `json:"salience"`
}

func printKhipu(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var nodes []vNode
	if json.Unmarshal(data, &nodes) != nil || len(nodes) == 0 {
		var m map[string]vNode
		if json.Unmarshal(data, &m) == nil {
			nodes = nodes[:0]
			for _, n := range m {
				nodes = append(nodes, n)
			}
		}
	}
	if len(nodes) == 0 {
		return
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	fmt.Printf("\n═══ khipu (%d nodes) ═══\n", len(nodes))
	for _, n := range nodes {
		fmt.Printf("  %-16s sal=%.2f %v\n      %s\n", n.Name, n.Salience, n.Tags, trimOneLine(n.Description, 100))
	}
}

func trimOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > n {
		return string([]rune(s)[:n]) + "…"
	}
	return s
}
