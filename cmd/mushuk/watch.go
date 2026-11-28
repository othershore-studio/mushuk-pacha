// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/othershore-studio/mushuk-pacha/internal/replay"
)

// cmdWatch follows a run directory live — "Inti", the god's-eye. It TAILS the
// append-only logs read-only (reopen + byte-offset + partial-line buffering, so a
// mid-write never corrupts a frame and the writer is never locked) and renders each
// turn as a small map + the Wawa's thought + its memory ops. A finished run replays
// identically; the only difference is whether the file is still growing.
//
// This is the terminal prototype of the projection core (internal/replay); the
// desktop/web viewer will consume the SAME Frame stream.
func cmdWatch(argv []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	forSec := fs.Int("for", 0, "safety cap in seconds for a live run (0 = follow until the run's end event)")
	poll := fs.Duration("poll", 300*time.Millisecond, "poll interval")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: mushuk watch [-for N] <rundir>")
	}
	dir := fs.Arg(0)

	st := replay.NewState()
	traceT := &tailer{path: filepath.Join(dir, "trace.jsonl")}
	rawT := &tailer{path: filepath.Join(dir, "raw.jsonl")}
	reason := map[int]string{}

	var deadline time.Time
	if *forSec > 0 {
		deadline = time.Now().Add(time.Duration(*forSec) * time.Second)
	}
	fmt.Printf("☉ Inti — watching %s (read-only)\n\n", dir)

	for {
		// Raw first, so the reasoning for a turn is on hand when we render it.
		if lines, err := rawT.poll(); err == nil {
			for _, ln := range lines {
				var r struct {
					Turn     int `json:"turn"`
					Response struct {
						Reasoning string `json:"reasoning"`
						Content   string `json:"content"`
					} `json:"response"`
				}
				if json.Unmarshal(ln, &r) == nil {
					s := strings.TrimSpace(r.Response.Reasoning)
					if s == "" {
						s = strings.TrimSpace(r.Response.Content)
					}
					if s != "" {
						reason[r.Turn] = s
					}
				}
			}
		}
		lines, err := traceT.poll()
		if err != nil {
			return err
		}
		for _, ln := range lines {
			if f, ok, err := st.Apply(ln); err == nil && ok {
				renderFrame(st, f, reason[f.Turn])
			}
		}
		if st.Ended {
			fmt.Printf("\n— end: %s —  reached=%v  |  memory: %d writes, %d reads, %d auto-surfaced  (auto_inject_off=%v)\n",
				st.EndNote, st.Reached, st.Writes, st.Reads, st.Surfaces, st.NoAutoInject)
			return nil
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			fmt.Printf("\n… follow cap reached (run still going) — last turn seen above …\n")
			return nil
		}
		time.Sleep(*poll)
	}
}

// tailer reads an append-only file incrementally: it reopens read-only each poll
// (so the writer's handle is never disturbed — the Notepad++-opens-without-locking
// property), reads from its saved offset, and only yields newline-terminated lines,
// buffering any partial trailing fragment until its '\n' arrives.
type tailer struct {
	path string
	off  int64
	buf  []byte
}

func (t *tailer) poll() ([][]byte, error) {
	f, err := os.Open(t.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // run dir not populated yet — not an error
		}
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	t.off += int64(len(data))
	t.buf = append(t.buf, data...)
	var lines [][]byte
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			break
		}
		line := make([]byte, i)
		copy(line, t.buf[:i])
		lines = append(lines, line)
		t.buf = t.buf[i+1:]
	}
	return lines, nil
}

// renderFrame draws one turn: a god's-eye map (agent path from the logged ground-truth
// positions, plus the target), the actions taken, the thought, and the memory ops.
func renderFrame(st *replay.State, f replay.Frame, thought string) {
	maxX, maxY := f.Pos[0], f.Pos[1]
	if f.HasTarget {
		maxX, maxY = max(maxX, f.Target[0]), max(maxY, f.Target[1])
	}
	for _, p := range st.Path {
		maxX, maxY = max(maxX, p[0]), max(maxY, p[1])
	}
	w, h := maxX+1, maxY+1
	grid := make([][]rune, h)
	for y := 0; y < h; y++ {
		grid[y] = make([]rune, w)
		for x := 0; x < w; x++ {
			grid[y][x] = '.'
		}
	}
	for _, p := range st.Path { // the trail (visited ground-truth cells)
		grid[p[1]][p[0]] = '+'
	}
	if f.HasTarget {
		grid[f.Target[1]][f.Target[0]] = 'T'
	}
	grid[f.Pos[1]][f.Pos[0]] = '@' // the Wawa, last so it wins its cell

	key := ""
	if f.HasKey {
		key = " \U0001f511" // carrying the key
	}
	at := ""
	if f.AtTarget {
		at = " @TARGET"
	}
	tgt := ""
	if f.HasTarget {
		tgt = fmt.Sprintf("  →T(%d,%d)", f.Target[0], f.Target[1])
	}
	fmt.Printf("── t%d  @(%d,%d) e=%d%s%s%s\n", f.Turn, f.Pos[0], f.Pos[1], f.Energy, key, tgt, at)
	for y := 0; y < h; y++ {
		fmt.Printf("   %s\n", string(grid[y]))
	}
	var tools []string
	for _, a := range f.Acts {
		tools = append(tools, a.Tool)
	}
	if len(tools) > 0 {
		fmt.Printf("   do: %s\n", strings.Join(tools, " · "))
	}
	if thought != "" {
		fmt.Printf("   ~ %s\n", oneLine(thought, 130))
	}
	for _, m := range f.Mem {
		d := oneLine(m.Detail, 72)
		if d == "" {
			d = "—"
		}
		fmt.Printf("   mem[%-7s %-13s] %s\n", m.Kind, m.Tool, d)
	}
	fmt.Println()
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > n {
		return string([]rune(s)[:n]) + "…"
	}
	return s
}
