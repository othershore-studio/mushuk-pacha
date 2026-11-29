// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/othershore-studio/mushuk-pacha/internal/replay"
)

//go:embed inti.html
var intiHTML []byte

// Kenney CC0 sprite sheets (Roguelike Base + Characters), vendored under assets/.
// 16px tiles, 1px margin → 17px stride. See assets/KENNEY-LICENSE.txt (CC0).
//
//go:embed assets/base.png
var baseSheet []byte

//go:embed assets/chars.png
var charSheet []byte

// cmdWatch follows a run directory live — "Inti", the god's-eye. It TAILS the
// append-only logs read-only (reopen + byte-offset + partial-line buffering, so a
// mid-write never corrupts a frame and the writer is never locked) and projects each
// turn into a replay.Frame. Two renderers share that one tail loop:
//   - default: a compact terminal map + thought + memory ops;
//   - -http <addr>: a browser canvas god's-eye (served + streamed over SSE).
//
// A finished run replays identically to a live one; the only difference is whether the
// file is still growing.
func cmdWatch(argv []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	forSec := fs.Int("for", 0, "safety cap in seconds for a live run (0 = follow until the run's end event)")
	poll := fs.Duration("poll", 300*time.Millisecond, "poll interval")
	httpAddr := fs.String("http", "", "serve the browser god's-eye on this address (e.g. :8750) instead of the terminal view")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: mushuk watch [-http :PORT] [-for N] <rundir>")
	}
	dir := fs.Arg(0)
	if *httpAddr != "" {
		return watchHTTP(dir, *httpAddr, *poll)
	}

	var deadline time.Time
	if *forSec > 0 {
		deadline = time.Now().Add(time.Duration(*forSec) * time.Second)
	}
	fmt.Printf("☉ Inti — watching %s (read-only)\n\n", dir)
	ended := runTail(dir, *poll, deadline,
		func(st *replay.State, f replay.Frame, thought string) { renderFrame(st, f, thought) },
		nil)
	if !ended {
		fmt.Printf("\n… follow cap reached (run still going) — last turn seen above …\n")
	}
	return nil
}

// runTail is the shared read-only tail+project loop. It calls onTurn for every "turn"
// frame and onEnd once when the run's end event arrives; it returns true if the run
// ended, false if it stopped at the deadline (zero deadline = follow forever). onEnd
// may be nil.
func runTail(dir string, poll time.Duration, deadline time.Time,
	onTurn func(*replay.State, replay.Frame, string), onEnd func(*replay.State)) bool {

	st := replay.NewState()
	traceT := &tailer{path: filepath.Join(dir, "trace.jsonl")}
	rawT := &tailer{path: filepath.Join(dir, "raw.jsonl")}
	reason := map[int]string{}

	for {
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
		if lines, err := traceT.poll(); err == nil {
			for _, ln := range lines {
				if f, ok, err := st.Apply(ln); err == nil && ok {
					onTurn(st, f, reason[f.Turn])
				}
			}
		}
		if st.Ended {
			if onEnd != nil {
				onEnd(st)
			}
			return true
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			return false
		}
		time.Sleep(poll)
	}
}

// --- the browser god's-eye: an SSE hub fed by the same tail loop ---

// frameMsg is what the page receives per turn — the Frame plus the carried-forward
// path and run identity, flattened for easy JS.
type frameMsg struct {
	Turn      int                `json:"turn"`
	Pos       [2]int             `json:"pos"`
	Target    [2]int             `json:"target"`
	HasTarget bool               `json:"hasTarget"`
	Energy    int                `json:"energy"`
	HasKey    bool               `json:"hasKey"`
	AtTarget  bool               `json:"atTarget"`
	Thought   string             `json:"thought"`
	Acts      []string           `json:"acts"`
	Mem       []replay.MemEvent  `json:"mem"`
	Path      [][2]int           `json:"path"`
	Model     string             `json:"model"`
	Seed      int64              `json:"seed"`
	Ended     bool               `json:"ended"`
	EndNote   string             `json:"endNote"`
}

// hub broadcasts frames to connected SSE clients and keeps the full history, so a
// browser that connects late (or reloads) replays the run from the start.
type hub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
	history [][]byte
}

func newHub() *hub { return &hub{clients: map[chan []byte]struct{}{}} }

// subscribe registers a client and returns its channel plus a snapshot of the history
// to replay first.
func (h *hub) subscribe() (chan []byte, [][]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan []byte, 1024)
	h.clients[ch] = struct{}{}
	hist := make([][]byte, len(h.history))
	copy(hist, h.history)
	return ch, hist
}

func (h *hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[ch]; ok {
		delete(h.clients, ch)
		close(ch)
	}
}

func (h *hub) broadcast(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.history = append(h.history, b)
	for ch := range h.clients {
		select {
		case ch <- b:
		default: // a wedged client never blocks the run; it just misses frames
		}
	}
}

func watchHTTP(dir, addr string, poll time.Duration) error {
	h := newHub()

	// One tail loop feeds the hub; it follows forever (no deadline) so a live run keeps
	// streaming and a finished run simply stops after its end frame.
	go runTail(dir, poll, time.Time{},
		func(st *replay.State, f replay.Frame, thought string) {
			if b, err := json.Marshal(frameMsg{
				Turn: f.Turn, Pos: f.Pos, Target: f.Target, HasTarget: f.HasTarget,
				Energy: f.Energy, HasKey: f.HasKey, AtTarget: f.AtTarget,
				Thought: thought, Acts: toolNames(f.Acts), Mem: f.Mem, Path: st.Path,
				Model: st.Model, Seed: st.Seed,
			}); err == nil {
				h.broadcast(b)
			}
		},
		func(st *replay.State) {
			if b, err := json.Marshal(frameMsg{Ended: true, EndNote: st.EndNote}); err == nil {
				h.broadcast(b)
			}
		})

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(intiHTML)
	})
	mux.HandleFunc("/run.json", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(dir, "run.json")) // 404 if the run predates run.json
	})
	mux.HandleFunc("/assets/base.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(baseSheet)
	})
	mux.HandleFunc("/assets/chars.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(charSheet)
	})
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		ch, hist := h.subscribe()
		defer h.unsubscribe(ch)
		for _, b := range hist {
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fl.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case b, ok := <-ch:
				if !ok {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", b)
				fl.Flush()
			}
		}
	})

	fmt.Printf("☉ Inti — serving %s at http://localhost%s  (read-only)\n", dir, addr)
	return http.ListenAndServe(addr, mux)
}

func toolNames(acts []replay.Act) []string {
	out := make([]string, 0, len(acts))
	for _, a := range acts {
		out = append(out, a.Tool)
	}
	return out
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

// renderFrame draws one turn to the terminal: a god's-eye map (agent path from the
// logged ground-truth positions, plus the target), the actions taken, the thought,
// and the memory ops.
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
	for _, p := range st.Path {
		grid[p[1]][p[0]] = '+'
	}
	if f.HasTarget {
		grid[f.Target[1]][f.Target[0]] = 'T'
	}
	grid[f.Pos[1]][f.Pos[0]] = '@'

	key := ""
	if f.HasKey {
		key = " \U0001f511"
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
	if len(f.Acts) > 0 {
		fmt.Printf("   do: %s\n", strings.Join(toolNames(f.Acts), " · "))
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
