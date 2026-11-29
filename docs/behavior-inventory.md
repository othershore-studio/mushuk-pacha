# Mushuk Pacha — behavior inventory

A code-grounded map of what the engine **actually does**, kept next to the code so it
versions with it (a mechanism change updates this file in the same commit). Purpose:
catch drift between intent and behavior. Line refs are `internal/run/run.go` unless noted.

Last audited: 2026-11-28 (after: mission port A1, Inti viewer, run.json, arrival-cue,
assert dial, no-auto-inject).

---

## Canonical experiment command

The make-read-a-verb / quest runs. **Override the defaults that matter or the run drifts.**

```
MUSHUK_URL=http://yuki:8080 ./mushuk.exe run \
  -world quest -emergent-goal -backpack \
  -think on -temp 1.0 -turns 160 -delay 0 -trials 1 -quiet \
  [-no-auto-inject] [-assert low|med|high] [-arrival-cue] \
  -seed N -dir runs/<name>/seed-N
```

Flag defaults that are NOT the experiment values (forget them → silent drift):
`-temp` 0.3 (we use 1.0) · `-turns` 200 (160) · `-world` big (quest) · `-delay` 2s (0) ·
`-think` default (we pin on) · `-cap` 6.

---

## Subcommands (`cmd/mushuk/main.go`)

| cmd | purpose |
|---|---|
| `hello` | prove the pipe: stream a one-line reply |
| `toolcheck` | confirm the model returns a parseable tool_call (the arch/coherence gate) |
| `run [flags]` | the world loop |
| `view <dir>` | render a run dir (trace/raw/khipu) as a readable digest |
| `watch [-http :PORT] [-for N] <dir>` | Inti — follow/replay a run (terminal map, or browser god's-eye over SSE) |

## `run` flags

| flag | default | meaning |
|---|---|---|
| `-world` | `big` | `big` (beacons→stone) · `quest` (fetch key→return to device) · `island` (tiny) · `tinyquest` · `smallquest`. `-scarcity` forces ItemCorridor. |
| `-seed` | — | master seed (drives RNG, menu shuffle, item scatter; PIN off a derived stream) |
| `-trials` | 1 | reach-target episodes (the navigation curve) |
| `-turns` | 200 | global max turns across all trials (safety stop) |
| `-reset` | 0 | store-or-lose: clear context every N turns (0 = only at trial boundaries) |
| `-cap` | 6 | max cognitive tool calls per turn before the turn ends |
| `-delay` | 2s | pause between turns (pacing / interrupt window) |
| `-dir` | `runs/<id>` | run directory for logs |
| `-temp` | 0.3 | sampling temperature (the Wawa's "character") |
| `-min-p` | 0 | min_p sampling (0 = omit) |
| `-think` | `default` | `enable_thinking` via chat template: `default` (model/server default) · `on` · `off` |
| `-effort` | `""` | `reasoning_effort` for models with graded thinking (e.g. `low`/`medium`/`xhigh`) |
| `-khipu-off` | false | **A/B control**: disable memory entirely (no tools, no auto-inject) = context-only |
| `-no-auto-inject` | false | **lazy memory**: keep the Khipu + recall tools but stop auto-surfacing ("Comes to mind"); ships the lazy self-model prompt. ⚠ does NOT gate the device bearing — see DRIFT #1 |
| `-assert` | `""` | lazy-prompt assertiveness: `low`\|`med`\|`high` (graded goal-recall scaffolding). Implies the lazy frame; pair with `-no-auto-inject` |
| `-arrival-cue` | false | percept cue "You have returned to the strange device." when back on it with the key (present-tense fact vs a stale self-plan) |
| `-emergent-goal` | false | give no goal; the agent must `check_terminal` then commit (diegetic quest-giver). In our quest runs this is ON |
| `-commit-as` | `goal` | frame the commit action: `goal` · `memory` · `journal` (does the label drive engagement?) |
| `-backpack` | false | scatter items + a backpack (pick_up/discard/check/save-info). In quest+backpack the KEY becomes an item (key-as-item) |
| `-bag-cap` | 0 | backpack capacity (0 = 10); small cap = forced-discard valuation test |
| `-cluster-items` | false | place a balanced mix clustered near the start |
| `-clue-paper` | false | one found-page clue near the start (involuntary read on arrival → auto-encoded) |
| `-scarcity` | false | forced-discard test (ItemCorridor: page+coin fill a cap-2 bag, then a better item) |
| `-auto-journal` | false | engine writes a place-node on each new cell (memory USE without initiative) |
| `-no-heading` | false | disable the held-heading (`set_heading`) tool |
| `-hygiene` | false | fade salience between trials + honest (hazy) recall of faded places |
| `-ablate-at` | 0 | wipe the Khipu just before this trial (MIT delete-a-note); 0 = never |
| `-keep-context` | false | keep chat history across turns (old mode); default = each turn fresh, Khipu is the only throughline |
| `-quiet` | false | suppress the live render |

Env: `MUSHUK_URL` (endpoint, default `http://localhost:8080`), `MUSHUK_TOKEN` (bearer, optional).

---

## Per-turn percept (what the Wawa reads), in order

`oneTurn` (`:780+`) + `world.View()`. Gating per line:

- **Goal line** — emergent-goal: omitted (`v.Goal=""`, goal lives in Khipu); else `GoalDesc()` injected (`:788`).
- **Where you are / Around you (beacon sights) / You came from** — always (perception).
- **Clue-page involuntary read** — `(CluePaper||Scarcity) && !KhipuOff`, once (`:797`).
- **Deus-ex phase cue** ("You have the key… go unlock") — `EmergentGoal && IsQuest && HasKey && !unlocked && !KeyIsItem` (`:807`). ⚠ DRIFT #3: ON for non-backpack quests, OFF for ours.
- **Stuck-nudge** — stuck streak ≥ threshold (`:817`).
- **"Your plan:"** — the held heading, always when set (`:823`).
- **"You recently recalled:"** — 1-turn echo of the last deliberate recall (`:826`), then cleared.
- **Device bearing** (`TerminalBeaconLine`) — `!KhipuOff && Khipu holds the device node` (`:833`). ⚠ DRIFT #1: NOT gated by `!NoAutoInject` → spoonfed in lazy.
- **Energy band / sun phase / home-vector ("where you began")** — `View()`, always (interoception / circadian / proprioception).
- **"Comes to mind"** (auto-inject, top-4 cued) — `!KhipuOff && !NoAutoInject` (`:843-844`).
- **Backpack contents** — `Backpack||CluePaper||Scarcity`.
- **Arrival-cue** — if `ArrivalCue` + on device + has key + not unlocked.
- **"You can:"** menu (shuffled).

## Tools & gating

- Always: `move`, `rest`, `eat`, `read`, `set_heading` (unless `-no-heading`); `sleep`/`wait` (and move/eat drop out at night).
- Khipu on: `remember_here`, `recall_nearby`, `recall` (in lazy, the only path to memory).
- Emergent-goal: `check_terminal` (on device, unchecked), the commit action (after checked), `unlock` (on device + key + not unlocked).
- Backpack: `pick_up` (item here), `discard` (bag non-empty), `check_backpack`, `save_item_info` (after a pickup).

## Memory mechanics
- **Auto-inject:** `Surface(cue,4)` top-4 cued nodes, Touched for recency; lazy = off.
- **Recall:** `recall(query)`→`Query(q,3)` top-3 (empty query rejected; result carried 1 turn); `recall_nearby`→adjacent remembered places.
- **Writes:** `remember_here`, `set_goal` (upserts the `goal` node), `save_item_info`.
- **Auto-encode ("can't unsee"):** device-message+PIN at `check_terminal`; goal-flip at key-pickup; clue-page on arrival.
- **autoNoteTerminal** (`:561`): engine writes the device place-node each trial when Khipu on (feeds DRIFT #1).

## Missions (port A1)
`MissionLog` tracks the quest: `check_terminal`→discover+activate `fetch-key` (target=key cell); key-pickup→complete it, activate `return-unlock` (target=device, PIN). Recorded in `trace.world.mission`. **Drives nothing yet** (parallel to the goal-node/flip; A2 will point the bearing at it).

## Quest mechanics
- `check_terminal`: reveals device-message+PIN, auto-encodes, sets checked. ⚠ DRIFT #2: returns the PIN on EVERY call though it claims "will not be shown again" (re-perception loophole).
- `unlock`: offered on device + key + not-unlocked; correct PIN → quest success.
- key-as-item (quest+backpack): the key must be picked up (full bag forces a discard); `hasKey` ⇔ key in pack.

## Body loop
Energy (interoception; `eat` food / `rest`), **day/night sun clock cycles** (night → only `sleep`/`wait`; `sleep` advances ⅓ day; far beacons hidden at night), stuck-nudge (executive self-correction).

## System prompts (`internal/prompt/prompt.go`)
`SystemPromptFor(noAutoInject, assert)`: ambient (`SystemPrompt`) / lazy (`SystemPromptLazyMemory`) / assert `low`·`med`·`high` (imply the lazy frame).

---

## DRIFT FLAGS — to close

1. **Device-direction leaks through `-no-auto-inject`.** `TerminalBeaconLine` (`:833`) is gated only on the Khipu *holding* the device node (written by `autoNoteTerminal`), not on `!NoAutoInject`. So lazy strips "Comes to mind" but still spoonfeeds the return bearing → return-navigation was never a memory test. **Fix:** gate it by `!NoAutoInject` (then lazy = direction-as-memory — re-stresses low-active models; the "make direction a memory" idea). **Retest the roster after.**
2. **`check_terminal` PIN re-readable.** Honor "will not be shown again": PIN only on the first check (`!terminalChecked`), digits omitted after. Encoding at first read is reliable (`created_turn=0` always), so recall becomes the only path. Closes the gpt-oss re-perception loophole.
3. **Deus-ex phase cue** (`:807`) spoonfeeds "go unlock" every turn in non-backpack quests. Decide: keep (non-backpack only) or retire in favor of missions/arrival-cue.
4. **Missions drive nothing (A1).** Next: A2 point the bearing at `Active().Target`; A3 retire the redundant goal-flip/terminal state so MissionLog is the single source of truth.
5. **Config-drift guard.** Pin the canonical command (above); a missing `-temp 1.0` / `-world quest` silently changes the experiment.

Note: #1 and #2 are the *same two cuts* the multi-device (#1) memory-world needs — resolving the drift and building #1 are the same work.
