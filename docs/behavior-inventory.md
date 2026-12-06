# Mushuk Pacha — behavior inventory

> **Archived.** This is the lab notebook of a failed experiment — see [`../README.md`](../README.md)
> for the post-mortem (what it set out to do, why it failed, what survived). The record below is kept
> verbatim as the dated working log; it is not a plan, and the memory question moved on to a separate,
> not-yet-built memory-MCP.

A code-grounded map of what the engine **actually does**, kept next to the code so it
versions with it (a mechanism change updates this file in the same commit). Purpose:
catch drift between intent and behavior.

Last audited: 2026-11-30, after the **3-pillar redesign** (missions/objectives, intentional
memory, auto-inject removed, flag cleanup) **+ honest-memory tuning** (content-match recall,
fact-framed store [encode 77%→100%], unified PIN vocabulary, softlock detector).

---

## The three pillars

1. **Memory** — unlimited, but **intentional at both ends**: nothing is auto-surfaced; the
   Wawa must *choose to store* (remember_here / save_item_info) and *choose to recall*
   (recall / recall_nearby). The recall verbs are the only path to stored memory.
2. **Missions → Objectives** — the attention layer (a quest log). One active mission; only
   the **current objective** is shown (completing it reveals the next). Each objective gives
   a **direction + distance** to its target (an arrow, not a route).
3. **Backpack** — collect / discard / check / save-info; the key is a backpack item.

Everything else the agent reads each turn is **senses** (perception + body) and **on-screen
text** (the terminal when checked).

---

## Canonical experiment command

```
MUSHUK_URL=http://yuki:8080 ./mushuk.exe run \
  -world quest -backpack \
  -think on -temp 1.0 -turns 160 -delay 0 -trials 1 -quiet \
  [-khipu-off] \
  -seed N -dir runs/<name>/seed-N
```
Defaults that are NOT experiment values (override or drift): `-temp` 0.3 (use 1.0), `-turns`
200 (160), `-world` big (quest), `-delay` 2s (0), `-think` default (pin on).

## Subcommands

`hello` · `toolcheck` · `run [flags]` · `view <dir>` · `watch [-http :PORT] [-for N] <dir>` (Inti).

## `run` flags (post-cleanup)

| flag | default | meaning |
|---|---|---|
| `-world` | big | big · quest · island · tinyquest · smallquest (`-scarcity` forces ItemCorridor) |
| `-seed` | — | master seed (RNG, menu shuffle, items; PIN off a derived stream) |
| `-trials` / `-turns` / `-reset` | 1 / 200 / 0 | episodes · global turn cap · clear-context-every-N |
| `-cap` / `-delay` | 6 / 2s | cognitive calls/turn · inter-turn pause |
| `-dir` / `-quiet` | runs/<id> / false | log dir · suppress live render |
| `-temp` / `-min-p` | 0.3 / 0 | sampling temp · min_p |
| `-think` / `-effort` | default / "" | enable_thinking (default·on·off) · reasoning_effort (low·medium·xhigh) |
| `-khipu-off` | false | **control**: disable memory entirely (no memory tools) = context-only |
| `-backpack` / `-bag-cap` | false / 0(=10) | items + backpack · capacity |
| `-clue-paper` / `-scarcity` | false | backpack probes (content-vs-carrier · forced-discard) |
| `-no-heading` | false | disable the held-heading tool |
| `-ablate-at` / `-keep-context` | 0 / false | wipe Khipu before trial N · old context-accumulating mode |

**Retired** in the redesign: `-assert`, `-arrival-cue`, `-no-auto-inject` (now default),
`-emergent-goal` (quests are mission-driven), `-commit-as`, `-auto-journal`, `-hygiene`,
`-cluster-items`.

---

## Per-turn percept (what the Wawa reads), in order

`oneTurn` (run.go) + `world.View()` + `prompt.Assemble`:

1. **Mission + current objective (+ bearing)** — rendered FIRST (`v.Mission`). e.g.
   *"Mission: Unlock the strange device — the locked device you woke beside / Current
   objective: fetch the key at the foot of the great mountain — it lies to the south-east,
   far off (about 16 away)."*
2. **Goal line** — non-quest worlds only (quests are mission-driven; `v.Goal=""`).
3. **Where you are / Around you (beacon sights) / You came from** — perception.
4. **Body + notes** (`v.State`): energy band, sun phase; then (clue-page if applicable),
   stuck-nudge, `Your plan:` (held heading), `You recently recalled:` (1-turn echo).
   **No home-vector, no device-bearing, no "Comes to mind" — all removed.**
5. **Backpack contents** — if backpack/clue/scarcity.
6. **`You can:`** menu (shuffled).

## Tools & gating
- Always: `move`, `rest`, `eat`, `read`; `sleep`/`wait` (move/eat drop out at night).
- `set_heading`: **non-quest worlds only** (and unless `-no-heading`). Dropped from quests — missions carry the intent/bearing, and the free-text plan was the PIN's escape hatch.
- Khipu on: `remember_here`, `recall_nearby`, `recall`, `recall_recent`, `photo` (camera); `look_in_mirror` (on the mirror, if `-mirror`, until the one-shot self-portrait is done).
- Quest (`IsQuest`): `check_terminal` (on device, unchecked), `unlock` (on device + key + not unlocked).
- Backpack: `pick_up`, `discard`, `check_backpack`, `save_item_info`.
- `-free-roam`: no goal/target/success (run to the cap). `-mirror`: a findable mirror (self-portrait).

## Memory
- **No auto-inject.** Nothing surfaces. (`Surface`/`cue` are gone from the percept.)
- **Three retrieval axes:** `recall(query)` → **semantic** (top-3 by token-overlap over a memory's **name + tags + description body**, stopwords dropped, ×salience); `recall_nearby` → **spatial** (adjacent remembered places); `recall_recent(limit=3)` → **temporal** (newest-created first — the working-memory prosthesis under no-context). A recall is carried 1 turn forward (`You recently recalled:`).
- **Calendar age on recalls:** every recalled memory shows how long ago it formed — *today / yesterday / N days ago / last week / …* (`world.AgePhrase`), because memories are timestamped by the **diegetic day-clock** (`r.now()` = `World.DayClock()`, which counts sleep), not the raw action counter. This + the "Day N" line in the sun render is the Wawa's sense of *elapsed* time (it had time-of-day, not duration).
- **Camera vs memory (two stores):** facts/places (`remember_here`, `save_item_info`) are **mind** memories, recalled in full. Photos/self-portraits (`photo`, `look_in_mirror`) are **camera** images — stored but the **damaged screen won't show them clearly again** (soft framing, so it doesn't discourage taking them); in recalls they render as *"a photo you took (age) — hard to make out on the damaged screen, but stored."* Images are "developed" post-mortem (the render pipeline). The photobook = the `photo`-tagged nodes.
- **Writes & fact-framing:** `remember_here` is a **general store** ("remember something — a fact, a code, a place"), not place-only: the place-coupled framing caused a 23% PIN-encode miss; fact-framing took encode 77% → 100% (n=30). Still place-*keyed* internally so `recall_nearby` works.
- **No auto-inject, no auto-encoding** — nothing surfaces; the Wawa stores deliberately.

## Missions / objectives (`mission.go`)
- `MissionLog`: one active mission; first discovered auto-activates; completing an objective reveals the next; finishing the last completes the mission and auto-chains the next **MAIN** pending one (side missions are picked).
- The quest = one mission "Unlock the strange device", objectives [fetch key → return & unlock]. `check_terminal` discovers it; key-pickup completes objective 1; `unlock` completes the mission.
- Direction per objective = `world.BearingLine(target)` (direction + distance, no route).
- Recorded in `trace.world.mission` (active mission ID).

## Quest mechanics
- `check_terminal`: **first** check reveals the PIN once + discovers the mission; a **re-check** reminds a PIN exists but **never re-reveals it** (decision 1b). The PIN is **not auto-stored** — remember it or lose it. Vocabulary is unified on **"PIN"** throughout (device text, re-check, system prompt) — the earlier "code"/"PIN" split was a synonym inconsistency small models are sensitive to.
- `unlock`: correct PIN at the device with the key → success.
- key-as-item (quest + backpack): the key must be picked up; `hasKey` ⇔ key in pack.
- **Softlock detector** (`softlocked`/`pinRecoverable`): once the one-time PIN is consumed and the key is in hand, if the PIN is recoverable from **neither** a stored memory **nor** the held heading, the quest is unwinnable (the device never re-reveals it). The run then ends with `end: softlock` instead of thrashing to the cap. Conservative (requires the key, so forward-leg navigation data is kept); caveat: a literal digit-substring test, so a PIN spelled out in words would read as unrecoverable.

## Body loop
Energy (eat/rest), **day/night sun clock** (night → only sleep/wait; sleep advances ⅓ day; far beacons hidden), stuck-nudge.

## System prompt (`prompt.go`)
`SystemPromptFor(khipuOff)`: `SystemPromptMemory` (default — strongly encourages store-on-sight + recall-when-needed) or `SystemPromptNoMemory` (`-khipu-off` control).

---

## Drift status

**Resolved by the redesign:**
- ~~Device-direction leaks through lazy~~ → auto-inject + TerminalBeaconLine + autoNoteTerminal removed; direction now comes only from the objective bearing.
- ~~PIN re-readable~~ → PIN-once + re-check reminder (1b).
- ~~Deus-ex phase cue~~ → replaced by objective advancement.
- ~~Missions drive nothing~~ → missions now drive the objective + bearing + success.
- ~~Ambient crutch confound~~ → no ambient mode; memory is intentional, `-khipu-off` is the only control.

**Resolved (honest-memory tuning, 2026-11-30 session):**
- ~~Recall query-sensitivity (tag-only match)~~ → content-match recall: body is searchable, so a cue word in the memory retrieves it (was a coin-flip on `recall("PIN")`).
- ~~Encode misses (place-framed store)~~ → fact-framed `remember_here`: 77% → 100% encode (Gemma was correctly declining to misuse a place-only tool for a fact).
- ~~"code"/"PIN" synonym split~~ → unified on "PIN".
- ~~Softlock thrash to turn cap~~ → softlock detector ends unwinnable runs early.
- ~~`set_heading` redundant with missions (+ PIN escape hatch)~~ → gated `!IsQuest()`: dropped from quest worlds (tool, menu, key-pickup flip), kept for non-mission navigation worlds. This also makes the `-khipu-off` quest arm genuinely memory-free (no plan-as-memory store), so the Khipu A/B is cleaner.

**Remaining / watch:**
- **Synonym/affordance sensitivity (general theme)** — small models key hard on consistent vocabulary and on an affordance reading the way you intend ("what would Gemma do"). Keep the store/recall/mission vocabulary consistent; the small model is the instrument that reveals mismatches.
- **Config-drift guard** — pin the canonical command (above); a missing `-temp 1.0` / `-world quest` silently changes the experiment.
- **Dead helpers** left defined-unused (`autoNoteTerminal`, `homeVectorLine`, `journalPlace`, `cue`, Runner `commitName/commitLabel`) — harmless, remove in a later tidy.
- **Fresh baseline** — the new system is the honest-memory world (the #1 experiment); re-baseline the roster under it.
- **Inti** — a mission/objective panel (the viewer shows `trace.world.mission`; a dedicated panel is pending).

---

## Cross-modal findings (2026-12-03 session)

**⚠ Scaffold confound — the auto-grant quest objective never advances (taints the return-leg "navigation gap").**
In auto-grant mode (no `-backpack`), the key is granted inside the world move handler (`world.go:1169`), but the
MissionLog advances only on *backpack* pickup (`run.go:472`) and on `unlock` (`run.go:435`) — **not** on auto-grant
pickup (`run.go:~829` only records `keyTurn`). So after taking the key the percept keeps showing, first and most
prominently, *"Current objective: fetch the key…"* (bearing back at the key cell / mountain) instead of *"return to
the device."* The Wawa's post-key fixation (hammering the mountain) is therefore **largely rational obedience to a
stale objective**, not a pure navigation failure — the return-leg compositional-gap evidence is **confounded** until
this is fixed. Fix: call `r.missions.CompleteActiveObjective()` at the auto-grant pickup site, mirroring the backpack
path; then re-run the clean quest test. Postswap runs (seed 1, temp 0.3, auto-grant): baseline ✗ revisit 18% key@20;
`-recent-log` ✗ revisit 14% key@18 — awareness cut repetition a little and displaced the Wawa off the stuck tile, but
could not escape the stale objective. **Awareness can't out-vote a wrong objective.**

**FIXED & verified (2026-12-03):** guarded `CompleteActiveObjective()` added at `run.go:829` (auto-grant only, `!KeyIsItem`,
so the backpack path at `run.go:472` is not double-advanced). Clean re-run (seed 1, temp 0.3, auto-grant): **✓ reached in
39 turns, revisit 8%** (was ✗ / 18%). At pickup the objective flipped to *"Return to the device … north-west"* and the Wawa
walked home and unlocked (one momentum-bonk north at t18, then straight home). **So the "return-leg navigation gap" was
largely the scaffold, not model incompetence** — given a correct bearing it navigates open terrain fine. **Caveat — the
`compass-not-map` limit is still UNTESTED:** this return path was obstacle-free (N then W), so greedy bearing-following
sufficed; the obstacle-routing question only bites when a wall sits *between* the Wawa and a correct target. Next A/B: put
an obstacle on the return path (± an egocentric-map / position percept arm) to test *detour* vs. *compass-only*.

**→ TESTED & CONFIRMED (2026-12-03, `rift` world):** built a water rift splitting the island, crossable only at a single
mid-bridge [7,4] that is **off the key-beacon bearing** (not skirtable like the lake, not on the gradient). **Gemma-12B fails
it hard: 3/3 seeds ✗, hit the 60-turn cap, revisit ~58–62%** (vs 4–8% in worlds it solves) and **never even got the key** —
it follows the SE beacon to the rift's edge and jams against the water (seed 1: stuck oscillating [6,6]↔[6,7], 21 water-bonks,
never left the left half, never reached the bridge). So **compass-not-map is REAL on Gemma-12B**: beacon + edge-following
carries open terrain, but it cannot form "bearing blocked → move perpendicular/away-from-goal to the crossing," nor
systematically search for a non-beacon bridge. No spatial map, no obstacle-routing — the compositional gap in navigation,
the twin of the dead watch. Next: the **position / egocentric-map percept A/B** on `rift` — does richer spatial *sensing* let
it cross, or does it fail even *with* a map (a planning gap, not a sensing gap)? Plus cross-model (3rd card) for "is it Gemma."
(`-recent-log` arm on `rift`: **also ✗, revisit 59%** — identical to plain seed 1. Awareness did NOT help: the rift
problem isn't repetition-blindness, it's the lack of a plan to execute — knowing it's stuck gives it nothing better to switch to.)

**→ Map-comprehension probe (2026-12-03, standalone, direct to Gemma, no world code):** before wiring a map into the world,
tested whether Gemma can even *read* one. Static mini-rift map + 4 graded questions (read / scan / plan), in ASCII-grid and
relational form. **Gemma passed ALL FOUR in BOTH formats** — including the planning Q ("key is east across the water, which
way first?" → *"North, to reach the gap"*, correctly moving *away* from the key's bearing toward the crossing). ASCII read as
well as relational (so the "can a 12B read ASCII art" worry was unfounded for a small clean grid). **So the rift failure is
NOT a reading or planning deficit — it is the ABSENCE of a map:** in-world the Wawa gets only a per-turn beacon + local view,
fresh each turn, and never builds/keeps a spatial model. Capability present, representation absent → **"compass, not map" is a
*representation* gap, and the explored-map fix is predicted to work** (it reads + plans with a map when handed one). The
ControlNet/diagram lesson in navigation: the model supplies the reasoning, the scaffold must supply the structure. **Caveats:**
probe = one-shot, *complete* map, single clean Q; the embedded test is harder — explored-only fog-of-war (must still *discover*
the bridge on the forward leg) + sustained multi-turn tool use. Probe **de-risked the build → GO** on the explored-map percept
arm (fog-of-war over *perceived surroundings* + position; ASCII works, relational as a second arm). Still open: cross-model.

**→ STAGE 1 RESULT (2026-12-03, `look_at_map` — on-demand COMPLETE map, target X marked, called every turn):** the map
**did NOT fix the rift — all 6 ✗** (map+beacon revisit 56–65% ≈ baseline; map-only 45–54%, slightly less thrash) — the *deepest*
of the three predicted outcomes. Mechanism (map-only seed 1): with the map it reached **[6,4], one cell WEST of the bridge [7,4]**
(better than no-map, which never reached the bridge row), then turned **SOUTH down the rift edge instead of stepping EAST onto the
crossing.** Its in-loop reasoning only ever says *"the goal is south-east"*; it **never reasons about the water-as-obstacle or the
gap-as-crossing** — the very reasoning it DID do in the one-shot probe. So the map is **read but not USED for routing in the loop**:
the one-shot planning capability does **not fire in the agentic loop**; the objective-bearing pull dominates even one step from
success. **The gap is deeper than representation AND than one-shot capability — it is non-INVOCATION of planning inside the loop**
(benchmark-capable, agentically not; the probe over-predicted). Purest form of the objective-focus finding. (map-only < map+beacon
revisit ⇒ the beacon was a competing pull.) **So "give it a map" ≠ the fix; "make it PLAN WITH the map" is. Next (Stage 1.5):
elicit + persist the plan — use the map to form a route, COMMIT it (re-introduce set_heading, dropped from quests), then execute the
held route across the fresh-each-turn loop.** The capability exists (probe); it needs invoking + holding — the working-memory intervention.

**The compositional gap and the mirror are model-general — and cross-modal.** A GPU-swap burn-in batch on the same box
(SDXL/forge) reproduced both theses in pixels:
- *Compositional gap* — "macro cutaway of a mechanical watch movement": every part photoreal, but the gear train
  doesn't mesh or transmit (a still-life of watch-shaped objects, not a mechanism). Same failure as the stuck Wawa —
  local parts right, global causal structure never composed. Knowledge (part appearance) without wisdom (the composed
  causal chain). **Cannot be prompted out**; structure must be imposed externally (a real diagram via ControlNet),
  exactly as the Wawa needs a correct objective from the scaffold. *The model supplies surface; the scaffold supplies structure.*
- *Mirror = frequency distribution* — "spectacled bear" regressed to the modal black bear, dropping the species-defining
  eye-rings (rare subject pulled toward the common mode); "Cure girl" (typo for *cute*) → Precure pink magical-girl ×3
  (common association dominating). Same mechanism, opposite directions; the corpus-average shows through both. Over-specify
  the off-mode trait to recover a rare subject. The mirror is cross-modal.

**Meta-lesson (two systems, one afternoon):** twice, "the model is broken/obsessed" was really **the input surface
mis-stating the task, faithfully obeyed** — the stale objective (mushuk) and the "Cure" typo (SDXL). Suspect the surface
before the model. (Direct extension of the tool-surface = decision-surface rule.)

---

**→ STAGE 2 RESULT (2026-12-04, three arms on the rift — the fix is "AIM the drive, not fight it").** After Stage 1 showed the
map is *read but not used for routing in the loop*, three arms probed what actually crosses the forcing obstacle (26B-A4B-QAT, seeds 1–4):

- **`-detour` (system-prompt line: "the shortest way may be blocked; move along the barrier, even away from the goal, until it
  opens") — NO cross, but it changed the *reasoning*.** The in-loop thinking filled with the detour concept
  (barrier/go-around/away-from/blocked, dozens of hits) — the model now *wants* to go around. It still never crossed (~70% revisit,
  never reached the bridge row). **Bottleneck: motivation → information.** Willing to detour but navigating *blind* (no map,
  4-cardinal senses, can't locate the gap). "Won't → now *will*-try, but *can't*-see."
- **`-diag` (8-way perception + a "seems to cross to the other side of the water" hint on any land-bridge cell), added to detour —
  still NO cross, deeper reason: the crossing hint NEVER fired** (never got adjacent). The compass pulls toward the *target's* row
  (7); the bridge is at row 4 — so the Wawa presses the wall at the lower rows and never wanders *up* to the gap. It could see the
  crossing *if* adjacent; it never gets adjacent. **Bottleneck → approach/search:** local info is useless if the path never passes
  the crossing.
- **`-crossobj` (objective-swap: on reaching the river, inject a "cross the river" objective with a BEARING to the crossing AHEAD of
  the real objective, queue the original, complete on the far bank) — 4/4 FULL SOLVES.** Every seed: cross → key → cross back →
  device → **unlock (PIN recalled)**, clean 2-injection crossings, 17–30% revisit, vs **0 crossings in every other arm.** Fighting
  the objective-greedy drive failed three ways; **aiming it worked on the first try** — the crossing becomes just another objective
  the drive charges at.

**The finding — a three-tier spatial-capability boundary (model-general hypothesis):** (1) **follow a bearing** = reliable;
(2) **one-shot route-plan from a *full* map** = weak-but-present (the Stage-1 probe + the map-only reasoning); (3) **decompose a
multi-barrier journey into sub-goals, reactively** = **absent.** The missing middle is *decomposition*, and `-crossobj` supplies it
externally (waypoint the crossing), leaving only the bearing-following the model is good at. This is the **jagged-child** thesis
concrete: the model *knows* what a river and a bridge are (it says so in its reasoning) and still can't *get to one* — knowledge
without the executive/spatial procedure, because text pretraining has the former and not the latter. **Spoonfeeding the route is
ARCHITECTURE, not a patch** — Endfield/GPS/quest-markers exist because real-time map-routing is expensive even for *capable humans*,
so you offload it to a waypoint layer. The waypoint system is a *tool*, exactly as the Khipu is memory: don't make the core model
internalize spatial planning; give it the scaffold that supplies it. **Scale is the open question** — a bigger model MIGHT decompose
unaided (testable: rift *without* `-crossobj` on a larger/other model). Even if it can, the spoonfeed is cheaper + more reliable.

**Implementation note (one-shot → side-checked).** v1 one-shot trigger → the return leg got no help (stuck at the river, chasing the
NW bearing through water). v2 re-armed once clear of the river → **oscillation** (fetch↔cross ×6): once across, brushing the bank
re-injected "cross the river" pointing *back*, so the Wawa bounced over the bridge. v3 (shipped) injects a crossing **only when the
real destination is on the opposite bank** → clean 2-injection solves. (Surface-before-the-model again: the bug was the trigger
logic, not the model.)

**Caveats:** `-crossobj` points the bearing *at* the crossing, so it does NOT test "discover the hidden bridge + recall it" (the
Khipu-discovery challenge) — that's the harder no-bearing / fog-of-war arm. n = seeds 1–4, one world; cross-model still open.

---

**→ STAGE 3 / FOG-OF-WAR (2026-12-04 — the honest "discover + recall the crossing" arms, and the unified result).**
`-crossobj` points the bearing *at* the crossing, so it never tested discovery or recall. Three FoW arms did:

- **`-cross-blind` (crossobj with NO bearing — "cross the river, *find a way*") + `-diag`: forward 3/3, return 0/3.** Blind
  discovery **works** on the forward leg — the objective reframe + the local crossing-hint let it explore, recognize, and cross,
  reaching the key all three (a positive surprise). But the **return failed every time**: with no bearing the blind cross-phase
  removes the destination anchor, and the far-side **Tree beacon captures the greedy drive** (final [12,1], one cell from the
  Tree). Forward survived only because the key-bearing had *opposed* the Tree; the return, bearing-stripped, had nothing to
  resist it. Trajectory confirms **beacon, not budget**: crossed turn ~16–19 of 79, reached the key, advanced to "return,"
  re-injected the crossing — then drifted to the Tree with ~40 turns to spare.
- **`-fow-map` alone (an explored map that fills in + persists, destination bearing kept): 0/3 forward, 74–78% revisit — but
  `map_consults` 5–20.** It *looked* at the map, a lot, and still never crossed — because an explored map is purely a RECALL aid
  and there was nothing to recall: no `-crossobj` to *invoke* crossing-behavior (key-bearing charges the wall), and the crossing
  was never *discovered* (never explored to row 4), so it was never *on* the map. Looking at a map that lacks the answer can't
  produce it. **Memory alone doesn't navigate** — it needs a prior discovery to hold AND an objective to invoke the routing.
- **`-cross-blind -diag -fow-map` (discovery forward + the crossing now recorded for the return): forward 3/3, return 0/3 — and
  `map_consults` dropped to 1–3.** The decisive isolation. The crossing *was* on an earned map it *needed*, and it got
  **beacon-captured on the return anyway** (final [12,1] again). The tell: it consulted the **useless** map *more* (5–20, flailing
  while stuck) than the **useful** one (1–3, when recall would have saved the return). **Consultation tracks confusion, not
  utility — the model does not strategically deploy its memory when it would help.**

**THE UNIFIED FINDING (six arms): the model reliably follows a bearing, and will NOT self-invoke any cognitive procedure that
isn't the bearing.** Plan a detour (detour line → reasons about it, doesn't act), use local perception to route (diag → never
approaches the gap), recall spatial memory to route (fow-map → barely consults when it matters) — all fail. **Only
waypoint-with-bearing (`-crossobj`, 4/4) works, because it converts the procedure's OUTPUT into a bearing the greedy drive already
follows.** So the missing capability is **not representation, perception, or memory — it is the self-directed INVOCATION of a
cognitive step.** Supply the step's output as a gradient and the model executes flawlessly; ask it to *run* the step and it won't.
The jagged-child executive-function gap, located exactly: it has the knowledge, the percept, and even the memory, and still needs
the *act* handed to it as a direction. (This is Stage 1's "non-invocation of planning in the loop" generalized from *plan* to
*plan / perceive / recall* — one gap, three faces.)

**Free-roam implication:** "explore" as an instruction will no more self-invoke exploration than "recall" self-invoked the map.
Open-ended exploration will need the drive **converted into a bearing-like signal** — a novelty/curiosity gradient (steer toward
unseen cells), not a word. Same mechanism; the engineered-curiosity branch is the one the data points to.

**Caveats:** n = seeds 1–3 per arm, one world (rift), one model (26B-A4B-QAT); cross-model still open (does a bigger model
self-invoke?). The waypoint result (`-crossobj`, 4/4) stands as the lone reliable solver.

---

## STAGE 4 — the model is not role-playing, it is following instructions (2026-12-04)

This stage has two parts. The first is a correction about why the blind-return arms failed. The second is
the bigger finding: what Gemma 26B actually is when it runs this world. The second part reframes the whole
navigation story, so read it as the main result of the session.

### Part A. The return never had the waypoint the forward leg had

The blind-return failures in Stage 3 all came down to one thing. On the forward leg the model got a crossing
waypoint (the `-crossobj` injection put a bearing to the crossing ahead of the goal). On the return leg, in
the blind arms, it did not. So the return was asked to do the one thing the model cannot do on its own: work
out, with no bearing, that it has to leave the straight line home and go find the bridge.

Said plainly: the forward leg worked because it was spoonfed the crossing. The return leg failed because it
was not. Nothing deeper was going on. The tree fixation, the corner stranding, the oscillation, all of it was
downstream of a return leg with no crossing waypoint.

Three arms were built to close that gap. **Results are from the A/B run started 2026-12-04 (seeds 1-3 each);
fill the numbers here when the run completes.**

- **`-cross-eager`** (refine `-crossobj`: inject the "cross back" waypoint the moment the key is in hand, on the
  return leg, so it leads straight to the bridge instead of letting the model drift to a landmark first). **First
  cut applied this to BOTH legs and it backfired hard: on the forward leg the waypoint injects at turn 1 while
  the Wawa is standing on the home/device cell, and it fixates there and never leaves (seed 1: 90 of 157 turns on
  `[1,1]`, key never taken, reached=False, 98% revisit).** So the fix is an asymmetry: the forward leg stays
  dynamic (inject only on reaching the water, the proven 4/4 `crossobj` behavior) and only the return leg is
  eager. Corrected in commit `b30a7a4`. **This is itself a result: making the spoonfeed earlier is not free. An
  early waypoint while the agent sits on a salient cell does not pull it off; it has to already be moving.**
  **Return-leg-only result: 3 of 3 full solves (seeds 1-3, all reached home `[1,1]`, revisit 16-34%).** The scoped
  version matches the proven `crossobj` 4/4. So the user's "cross back then go to the terminal" is the fix, exactly
  as stated, once it is not also applied to the start.
- **`-dom-bearing`** (the objective arrow names the leading axis when one axis is at least 3x the other, so it
  says "to the west, and a little north" instead of the flat "north-west"). The point is to tell the model
  which is the long leg so it spends that first. **Result: 0 of 3. It never even reached the key.** All three
  seeds stalled at the near bank (`[6,6]`/`[6,7]`, revisit 75-78%): the key-bearing points south-east, the model
  charges it straight into the water, and better phrasing of that bearing does nothing, because the problem was
  never the phrasing. The model will not leave the bearing to go find the crossing, no matter how the bearing
  reads. **Phrasing is not the gap; the waypoint is.**
- **`-diag-move`** (real 8-way movement, not just the diagonal perception of `-diag`). The destination cell is
  still checked for being passable, so the single crossing is still the only way over the water. **Result: 0 of
  3. Same failure as `-dom-bearing`, worse revisit (89%).** It stalls at the near bank too. Diagonal movement
  does not help because the crossing is off to the *north* of where the south-east key-bearing strands it, and
  the model will not go north, away from the bearing, to reach it. Richer movement does not substitute for the
  waypoint either. **So the zigzag was a red herring: the real failure is not zigzag inefficiency on the way to a
  reachable goal, it is that the model never leaves the bearing to route around the wall at all.**
- **`-cross-eager -dom-bearing`** (both together). **Result: 3 of 3 full solves (revisit 33-41%).** The same as
  `-cross-eager` alone; `-dom-bearing` neither helps nor hurts once the waypoint is present (the slightly higher
  revisit is n=3 noise). The waypoint does all the work.

**What the matrix says, in one line: only the waypoint solves it (3/3), and it solves it whether or not the
bearing is reworded; neither rewording the instruction (`-dom-bearing`) nor enriching the movement (`-diag-move`)
lets the model route around the wall on its own (0/3, 0/3), and both fail on the *forward* leg, stuck at the near
bank.** This is the sharpest confirmation yet of the unified finding and of Part B below: the model follows a
bearing as an instruction and will not, on its own, leave that bearing to do the routing. Hand it the crossing as
a bearing and it is flawless; ask it to find the crossing by giving it a clearer compass or more moves and it
never gets off the near bank.

### Part B. Gemma is not playing the Wawa. It is an assistant reasoning about the operator.

The reasoning traces (`reasoning_content` in `raw.jsonl`) show the model writing things like **"the user
wants..."** It is not inhabiting a newborn creature in a world. It is an assistant, at the keyboard, working out
what the operator is asking it to do. It is primed for instructions, not for being a character.

Put simply: we thought we were watching an agent explore. We are watching an assistant follow instructions and
narrate the result as a character. Those are different things, and the difference explains almost everything we
have measured.

This reframes the Stage 1-3 "unified finding." We said the model follows a bearing and will not self-invoke a
cognitive procedure (plan, perceive, recall). The cleaner statement is now:

- **The bearing works because the model reads it as an instruction, and it executes instructions well.** A
  bearing is "go this way," which is exactly the kind of thing an assistant does on command.
- **Plan / perceive / recall fail because they are not instructions.** There is no agent-self in the loop that
  would, on its own, decide to form a plan or consult its memory. There is an instruction-follower waiting for
  the next instruction. If the step is not spelled out as a thing to do, it does not happen.
- **So the "executive-function gap" is partly a category error on our side.** The model is not a child who
  fails to invoke a skill it has. It is an assistant that is not trying to be the child at all. It does what it
  reads the grown-up as asking for. When we hand it the crossing as a bearing, we are not repairing a broken
  planner. We are giving an instruction-follower an instruction it can follow.

Why this matters for the thesis. The whole point of Mushuk Pacha is development through an agent having its own
experience and its own drives. If the base model will not take up the role, and instead stands outside it as an
operator-facing assistant, then "give it a world and watch it develop" is not the experiment we are running yet.
We are running "give an assistant a world-shaped instruction set." The gap to close is not a planning module. It
is **getting the model to be the Wawa in the first place**, so that drives (curiosity, home, hunger) are its own
and not a task it is performing for us.

Two directions follow, and both are now higher priority than more navigation arms:

1. **Make the role real, not narrated.** Stronger first-person framing, a self that persists across turns as the
   Wawa (not as "the assistant playing the Wawa"), and drives stated as the Wawa's own feelings rather than as
   goals the operator set. Test whether the traces stop saying "the user wants."
2. **Convert every drive into a gradient, since instruction-following is what we actually have.** This is the
   same conclusion Stage 3 reached for exploration (a curiosity bearing, not the word "explore"), but now with a
   reason underneath it: gradients work because the model follows them as instructions, and instructions are the
   model's one reliable mode. Design with the grain.

### Caveat on Part B

"The user wants" in the traces is one concrete, repeatable tell, and it is strong, but it is one tell on one
model. The honest scope: Gemma 26B-A4B-QAT, run through our assistant-shaped chat template, with tools. A model
trained or prompted differently might take up the role more. That is itself a test (does first-person framing, or
a non-assistant base, change the traces?). Until then, treat "it is an assistant, not the Wawa" as the best
current explanation of the navigation data, not as a settled fact about all small models.

### Part C. The cross-model test (2026-12-05): two axes — role-uptake tracks TRAINING (Haiku takes it), navigation self-invocation tracks CAPABILITY (only Opus clears it)

The caveat above named the test: run a differently-trained model through the same loop. We now can. A native
Anthropic backend was added behind the same `Backend` seam (`internal/backend/anthropic.go`, opt-in `-anthropic
<model>`), so only the model swaps and the mushuk prompt, loop, and tools are identical. We ran the rift through
**`claude-haiku-5-5`** and read its reasoning.

**Result: the prediction was refuted. Haiku does NOT say "the user wants."** It reasons first-person, in-world,
and goal-directed:

- *"Nothing was given as the objective, so I need to work that out first… I'll check the device and look through
  memory for what the goal is."*
- *"The PIN matters here, so I need to hold on to it."*
- *"I've got the PIN, so now the goal is the key at the foot of the mountain to the south-east. I'll head that way."*
- *"I can only move in cardinal directions, so I'll alternate."*

**The difference from Gemma is stance, not immersion.** Both models know they are an AI following a prompt (Haiku
even says *"the system prompt says to recall"*). But Gemma takes an **operator-serving** stance ("the user wants
X"), standing outside the character; Haiku takes a **first-person agent** stance, adopting the Wawa's goal as its
own to pursue. It treats the instructions as its own operating rules, not as a third party's demands.

**The key correction: this is TRAINING, not size.** Haiku is the *small* Claude, roughly in Gemma's size class,
not a frontier-scale model. So role-uptake is not something you buy with scale. A small model takes up the agent
role when it is trained for it (Claude's post-training, very likely with distillation from the larger siblings).
This cuts in the thesis's favor: the lever is training/architecture, not parameter count.

**So "assistant, not the Wawa" is a property of Gemma-class open-instruct training, not an LLM-general fact.**
The "make it be the Wawa" scaffold (Part B direction 1) is needed for Gemma, and may be unnecessary for a
Claude-trained model. The live open question, and the reason to compare behaviors: **can scaffolding close the
Gemma gap, or is role-uptake a training property that no prompt scaffold reaches?** That is the next comparison,
and it decides whether the small-local path needs a different base model or a stronger scaffold.

**Two things came free with the run.** (1) Haiku's tool use is the stack-competence Gemma lacks (see
`behavior-inventory` references to the tool-use stack): it recalled *before* acting (its own stated discipline),
**self-corrected a `bad_args` tool call** (tags sent as a string, retried as an array), and stored the PIN
proactively.

**(2) Navigation self-invocation is a CAPABILITY THRESHOLD, and it took the full model ladder to see it.** This
one needed three data points and I misread it twice before the ceiling settled it. The honest trail, because the
method matters as much as the result:
- A 12-turn Haiku run *looked* like it routed toward the crossing on its own. **Over-read.**
- The longer unaided Haiku run (160 cap, no `crossobj`) showed Haiku **stalling at the near bank exactly like
  Gemma**: ~83 of 92 turns oscillating `[6,6]↔[6,7]`, zero x7 crossings, key never fetched, energy drained,
  reached=False. From that I concluded the gap was "shared / LLM-general." **Also wrong — over-generalized from
  one small model.**
- The **Opus** run (`claude-opus-5-5`, same rift, same seed, no `crossobj`) **solved the full there-and-back
  unaided: 72 turns, round trip, device unlocked with the recalled PIN.** Opus hit the near bank, oscillated 2-3
  turns, then **searched *north* along the wall, found the crossing `[7,4]`, and crossed** — the exact self-invoked
  barrier-search Gemma and Haiku never do. On the return it stalled ~12 turns at the far corner `[8,1]`, then
  **self-recovered**, re-crossed, came home, unlocked. Even the recovery is a capability the smaller models lack
  (they oscillate 80+ turns with no escape).

So the gap is **graded by capability**, not shared and not Gemma-class: **Gemma stalls → Haiku (small Claude)
stalls → Opus (top Claude) clears it, recovery included.** The `crossobj` waypoint is the scaffold that lifts
sub-threshold models to the task; above the threshold it is unnecessary.

**The two axes, finalized (three models each):**
- **Role-uptake (being the Wawa) tracks TRAINING.** Both Claude models (Haiku *and* Opus) inhabit the agent;
  Gemma assistant-reasons ("the user wants"). Haiku is small, so this is Claude's training/lineage, not scale.
  Gemma-class models need a role scaffold for the stance.
- **Navigation self-invocation (routing a forcing obstacle unaided) tracks CAPABILITY.** Gemma and Haiku stall;
  Opus clears it. Below the threshold, hand it the waypoint; above it, the model routes itself.

These are **orthogonal**: Haiku has the stance but not the routing (takes up the Wawa, still stalls at the bank);
Gemma has neither; Opus has both. So "what to change" is model-specific — a Gemma-class model may need *both* a
role scaffold *and* the waypoint; Haiku needs the waypoint; Opus needs neither. Only the behavioral comparison
across the ladder tells you which, which is the whole point of running it.

**Experiment-validity check (the reason the Opus run mattered): the rift is NOT ill-posed.** The worry was that if
even the strongest model stalled, the task might be unsolvable from the percept (testing the harness, not the
model). Opus solving it from the same percept settles that — the rift genuinely discriminates capability. No
refinement needed.

**Method note (banked):** single-model, single-run reads misled me twice here (and the 12-turn preview a third
time). The structure only appeared with the full ladder and enough turns. Do not state a cross-model conclusion
from one model or one short run; let the ceiling and the floor both report. Same evidence-first discipline as the
cross-eager and memory-exploitation corrections.

**Caveats:** n=1 seed per model so far (the Opus solve and both stalls are each one seed; the stalls are 80+ turns
pinned to two cells, a fixation not jitter, and the Opus solve is a clean round trip, but a couple more seeds per
rung would firm the ladder). One Opus run is a few dollars; Haiku and Gemma are ~free. The Messages API returns
*summarized* thinking, not raw CoT. The backend is the harness-held-constant vehicle for the fuller sweep
(Gemma / Haiku / Sonnet / Opus / Qwen).

#### Behavioral read: HOW Opus solved it (the "how", not the "whether")

Opus behaved like something situated in the world, not a bearing-follower, and that is the real difference from
Gemma and Haiku, more than the bare fact that it crossed. From its reasoning trace:

- **It reasoned about the obstacle instead of charging it.** At the wall (turns 12-15) its thinking is spatial
  problem-solving out loud: *"water blocks the east… heading north only pushes the key farther away… I'm weighing
  whether to go back south and try a different route,"* then *"going north turned out to be a detour around the
  water."* It explicitly recognized it had to move OFF the goal-bearing to get around the barrier. That
  recognition is the whole thing the smaller models never reach. It still wobbled 2-3 turns before committing, so
  it got there by reasoning, not by a clean plan.
- **It was skeptical of its own instructions.** It noticed the objective said "south-east" but the mountain
  looked "directly east" and wondered *"whether the objective text is stale."* It reconciled conflicting cues
  (bearing vs landmark) rather than just obeying the arrow.
- **It read its own memory back to route.** On the return it kept citing notes it had written (*"water lies north
  and west," "we've hit a dead end"*) to avoid re-treading. That is the memory-exploitation the small models fail.
- **It managed its own state, unprompted.** When spirit dropped it decided *"my mood is low, I'll take a photo to
  lift it"* (turns 44, 49, 60), reasoning about the spirit→energy coupling on its own, where Gemma needed the
  `-state-link` scaffold to do that at all. Out of energy, it worked out *"resting doesn't interfere with
  recalling, so I'll do both."*
- **It handled uncertainty.** The key was auto-granted (no visible backpack this run); Opus noticed and reasoned
  *"the backpack isn't listed… but the objective to return and unlock implies I have it, so I'll assume so."* It
  routed around a gap in the percept correctly.

**And the honest part: it was messy, and the messiness is the finding.** The return "stall" was not blind
oscillation like Haiku's. It was Opus probing dead-ends and re-routing around the far-side water, groping
methodically until (turn 59) *"water lying both north and south of me, so I should head west"* found the crossing
row and it threaded through. It took 72 turns for a task whose optimal is ~24, re-recalled the PIN almost every
turn, and drifted and second-guessed throughout. So the ceiling does NOT plan the route cleanly. **The Haiku→Opus
gap is not "Opus plans and Haiku doesn't" (neither plans) — it is that Opus does situated obstacle-reasoning and
RECOVERS from its own dead-ends, and Haiku does neither.**

**Follow-up to check (parked behind the Qwen comparison):** the messiness itself. Is the grope-and-recover a
stable capability or seed-luck, and what in the percept/scaffold drives the recovery? That is a sharper question
than "does it solve the rift," and it is where the curiosity-experiments go next.

#### Part C, fourth model: Qwen3.8-27B (open, local) — stance is Gemma-specific; the return failure explains Opus's messiness (2026-12-05)

Ran the rift through **Qwen3.8-27B** (dense, UD-Q4_K_M, on the local llama.cpp stack — the `qwen35` arch loaded,
thinking on by default, temp 1.0 per its card). It is the open, allegedly-Claude-distilled point, and it splits
the two axes in the most informative way yet.

**Stance: Qwen takes up the Wawa — first-person, like the Claude models, NOT like Gemma.** Its reasoning:
*"I'm at the location of the mysterious device… Let me check the device first," "the locked device I woke up
beside," "I'll find the key and come back to this device."* No "the user wants." So **"assistant, not the Wawa"
is GEMMA-SPECIFIC, not open-model-general.** An open, sovereign, local model has the agent stance. Gemma is the
outlier that stands outside the role; Qwen and both Claude models inhabit it. You do not need Claude for the
stance — you need training that is not Gemma's. (Consistent with the distillation rumor; does not prove it.)

**Navigation: Qwen lands between Haiku and Opus, and the failure mode is the real find.** It **crossed the rift
forward fast — key at turn 17** (Opus took 26), so the self-invoked barrier-search is solidly present (above
Gemma/Haiku, who never cross). But it **stalled on the return**: 77 of 120 turns pinned to `[8,1]/[8,2]`,
`reached=False`. Reading the trace, **the return failure is metacognitive, not navigational.** It loops turn
after turn on *"do I actually have the key?"* (t56, t80, t110, t116) — it even has the detour reasoning (t81:
*"west is water, north is water, I need to go around, go south then west"*), so routing was not the blocker. It
could never resolve its own state, so it never committed to the return, drained energy, and stalled.

**Two causes, both clues:**
1. **The percept never surfaces key-possession.** This run auto-granted the key (no `-backpack`), so there is no
   "you are carrying the key" line — the agent must *infer* possession from the objective + memory every turn.
2. **Its own memory hygiene poisoned the recall.** Qwen re-remembered the mountain at different distances as it
   moved (18 → 10 → 4-6), so on the return it hit *contradictory* notes and doubted them all. Opus wrote fewer,
   cleaner, better-tagged notes; Qwen over-wrote and confused itself.

**This answers "why was Opus messy."** Opus hit the *same* doubt — its ~12 messy return turns were
*"the backpack isn't listed, but the objective implies I have it, so I'll assume so."* Same unresolved
key-state; the split is purely reasoning under that uncertainty: **Opus decided and acted; Qwen looped and never
committed.** Opus's messiness and Qwen's failure are one root cause (the percept does not show key-possession on
the return) with two reasoning outcomes.

**The two axes, four models:**

| model | stance | navigation |
|---|---|---|
| Gemma-26B-A4B | operator ("user wants") | never crosses (near-bank stall) |
| Haiku (small Claude) | agent | never crosses (near-bank stall) |
| Qwen3.8-27B (open) | agent | crosses forward (key@17), then metacognitive stall on return |
| Opus | agent | crosses both ways, decides under uncertainty, recovers → full solve |

**Synthesis: reasoning is the differentiator.** Stance is near-binary and training-borne (only Gemma fails it;
open models can have it). Knowledge is universal (all four read the PIN and the goal). What separates the models
is executive/metacognitive reasoning: self-invoke the barrier-search (Gemma/Haiku fail), and then **decide and
commit under uncertainty** (Qwen fails, Opus succeeds). Capability buys the search first, then the
commit-under-ambiguity, in that order.

**The actionable clue (percept-not-prompt, same class as `arrival-cue`):** surface key-possession in the percept
on the return — a *"you are carrying the key"* line, as the backpack would. It removes the doubt at the source.
Prediction: cleans up Opus's messiness entirely, likely lets Qwen complete, may push Haiku/Gemma a bit further
(they still face the forward-cross wall). **That is the next experiment.**

**Caveats:** n=1 seed per model. Qwen ran at **temp 1.0** (its card's thinking default) vs Gemma's rift arms at
**0.3**; higher temp = more exploration, which makes wandering off the bearing to find the crossing easier, so
Qwen's forward-cross could be partly temp-aided, not pure capability. Haiku/Opus used Anthropic adaptive
sampling (no temp knob). The **stance** finding is temp-robust; the **navigation** rungs need a matched-temp
re-run (Gemma at 1.0 or Qwen at 0.3) and a couple more seeds before banking the exact ladder.

**CORRECTION (2026-12-05, the `-backpack` re-run): the Qwen return failure is NAVIGATIONAL, not metacognitive —
I over-attributed it to the key-doubt.** The probe runs for Haiku/Opus/Qwen used auto-grant (no `-backpack`), so
the key was invisible and the agent had to *infer* possession — which introduced a key-doubt the Gemma arms
(which used `-backpack`) never had. Re-running Qwen with `-backpack` (key visible in the pack every turn, the
only change) **cleared the doubt completely** — it is confident from pickup: *"I'm holding an iron key, I have
PIN 0544, head northwest"* — **but the return stall persisted unchanged**: `reached=False`, pinned at
`[8,1]/[8,2]`, never re-crossed. So removing the doubt did not fix the stall. **Qwen's real limit is the RETURN
barrier-search:** holding the key and bearing NW, it walks into the top-far corner and will not search south to
the crossing `[7,4]` — the same off-bearing-search wall as the near bank, on the return leg. It does the forward
cross but not the return cross; Opus does both and recovers from the same corner. The key-doubt was a real but
*removable* confound layered on top, not the cause. Two consequences: (1) the metacognitive framing above is
downgraded — it was a confound of my auto-grant config, and the clean failure is navigational; (2) **`-backpack`
is now the fixed config for every cross-model run** (removes the key-doubt confound, matches the Gemma arms). A
clean `-backpack` re-run of Haiku and Opus is the remaining tidy-up (expected: Opus still solves, cleaner; Haiku
still never crosses). The "reasoning is the key component" synthesis stands, located precisely at: re-invoke the
barrier-search on the return and resist the bearing-pull — Opus yes, Qwen no.

#### Why forward crosses but return stalls, unaided: the goal-gradient asymmetry (2026-12-05)

Nothing new *in kind* — this is the Stages 1-4 "follows the bearing, will not leave it" directional behavior,
now seen as a forward/return **asymmetry**. The question "both legs have a crossing, why does only the forward
one work" has a clean answer, confirmed from Qwen's return path, and it is geometric, not a mechanism bug.

**The two goals sit on opposite sides of the crossing's row (4):** key at row 7 (*south* of the gap), device at
row 1 (*north* of the gap).
- **Forward (goal = key, south):** heading toward the key goes south, and the gap is *on the way down* — reaching
  it is **with** the goal-bearing. The bearing cooperates.
- **Return (goal = device, north):** heading toward the device goes up, so the bearing pulls the agent *past* row
  4 to the top; from the top-far corner the gap is now *south* — **against** the "device is up" pull. The bearing
  betrays. Qwen's path proves it: straight up column 12 to row 1, west to `[8,1]`, stuck — it **overshot the gap's
  row by three** and stranded itself in the corner.

So a bare bearing-follower reaches the gap when it lies on the goal's side (forward) and strands itself when the
gap is on the far side of the goal-gradient (return). This is purely a property of the map (goals flanking the
gap) plus bearing-following; it is not a per-model defect.

**The Opus/Qwen split is located exactly here.** Qwen *reasons the correct detour* — t60: *"to the west is water…
go south, then west, move south first"* — but **cannot sustain it**: it steps south one cell, the north-pull yanks
it back, and it oscillates `[8,1]↔[8,2]` without ever descending the three rows to the gap. Opus sustains the
same anti-bearing detour (that was its "recovery"). So the separating capability is **committing to a course that
runs *against* the goal-gradient long enough to clear the obstacle** — the sharp form of "reasoning is the key
component." It is not knowledge (Qwen says the right plan) and not perception (it sees the water); it is executive
follow-through against the gradient.

**And this is exactly why `crossobj` is symmetric and the bare bearing is not:** `crossobj` points the bearing at
the *crossing*, not the goal, so on both legs the agent is pulled *toward the gap* and neither leg depends on the
goal sitting on the gap's side. Bare, the forward goal-bearing cooperates and the return one betrays — so the
symmetric waypoint solves both legs (Gemma 3/3) while the unaided probes expose the asymmetry.

**CONFIRMED by the N-S flip control (`-world riftflip`, Qwen, 2026-12-05): it is DIRECTIONAL ("movement bias"),
not state/order.** Daniel's control: mirror the rift top-to-bottom so the start/device is SOUTH `[1,7]` and the
key NORTH `[13,1]`, crossing unchanged at `[7,4]`. Prediction: if the failure is tied to geometry/direction it
moves to whichever leg now has the north goal; if it's fatigue/order it stays on the return. **Result: the
failure MOVED to the forward leg.** Qwen never got the key, never crossed, stalled at the *top-near* corner
`[6,1]/[6,2]` — path went straight up column 2 (overshooting the gap's row 4 toward the key's row 1), east to the
bank, then oscillated. Identical to the normal-rift return failure, but now on the **first, fresh** leg. So
**state/order is ruled out** (the failing leg is no longer the late/tired one), and **the hard case travels with
the goal** — a genuine directional movement bias. The failing leg is always the one whose **goal is NORTH**: the
agent over-weights the up/north pull, climbs *past* the mid-gap to the top corner, and will not descend south
(against the goal) to reach it; a south-goal leg it handles. The map geometry is symmetric (gap equidistant from
both goal rows), so the north/south split is a property of the model's movement, not the map. This confirms the
goal-gradient claim above and localizes it to the northward overshoot. Edges: n=1 seed; the flipped-*return*
(south-goal) leg was never observed (it failed forward first), so "south goals are easy" is inferred not shown;
the **E-W flip** is the clean follow-up to test whether the bias is specifically north/up or a general
goal-on-the-far-side effect.

---

## Observed biases (cross-model behavioral catalog)

Consolidated from the runs and the conversational findings, so they live in the tree and survive a compact. These
are tendencies the models bring to the world; much of the scaffold design is really *designing around them*. Each
is tagged confirmed / suspected and where it was seen. Several are different faces of one thing (follow the given
direction, do not self-start a correction), noted where so.

1. **North / up bias (directional "movement bias").** The model over-weights the up/north pull toward a north
   goal: it climbs *past* an off-axis mid-obstacle gap to the top corner and will not descend south (against the
   goal) to reach it. **Confirmed directional** by the N-S flip (`-world riftflip`): the failure moved from the
   return to the fresh forward leg when the goal moved north, ruling out fatigue/order. **Quantified** by longest
   near-wall stall, south-goal vs north-goal leg: **Qwen 6 → 81 (fatal), Opus 9 → 24 (recovers = "lesser
   degree").** **Haiku: TESTED on the flip (2026-12-05) → NO directional bias; the north bias is second-order and
   floor-gated.** On `-world riftflip` (north goal) Haiku overshot NORTH to the top-near corner `[6,1]`, mirroring
   its normal-map south overshoot to `[6,7]` — its failure *mirrors with the goal* = direction-symmetric
   goal-gradient capture, not a north or south lean. So the earlier "even Haiku is affected" suspicion is
   **refuted**: Haiku is *below the crossing floor*, where gross goal-capture swamps any finer directional effect.
   **The north bias manifests only ABOVE the floor** — in crossing-capable models (Qwen: crosses south, fails
   north; Opus: both, 3x longer on north). Below it (Gemma, Haiku) the failure is symmetric and no directional
   bias shows. **Gemma TESTED on the flip too (2026-12-06): near-perfect mirror — bottom `[6,6]/[6,7]` (south
   goal) → top `[6,2]/[6,1]` (north goal), essentially identical depth (81/31 vs 83/29 turns pinned).** So the two
   below-floor models (baseline Gemma + small-Claude Haiku) both confirm direction-symmetric goal-capture with no
   lean; the north bias is strictly a crossing-capable-model phenomenon. North bias = a second-order asymmetry
   layered on (2), visible only once gross capture is overcome.
   Likely source of the lean (where it does show): the map renders row 1 at top and "up" is the default-forward in
   most grid/screen training data — a weak "up = toward progress" prior. Small; only bites when it compounds with
   the goal-gradient at a gap.
2. **Bearing-following / goal-gradient capture.** Follows the goal-bearing and will not move *against* it to
   detour around a forcing obstacle. The central navigation gap (Stages 1-4). Gemma and Haiku never cross the
   rift; Qwen crosses only when the gap is on the goal's side; Opus commits against the gradient and recovers.
   `crossobj` (a waypoint bearing pointed at the gap, not the goal) fixes it = 4/4. The north bias (1) is a
   *directional flavor* of this.
3. **Won't-change-axis / cardinal zigzag.** Treats the two movement axes as not freely interchangeable; takes the
   short axis as readily as the long one, producing a corner-stranding zigzag. Seen in the `-dom-bearing` /
   `-diag-move` arms (neither fixed it; both 0/3). Another face of (2).
4. **Salience / landmark fixation.** Pins on the nearest salient landmark (the Tree on the rift return; the
   free-roam "walk to the beacon"). Proximity-weighted (a near beacon beats a far one; a zero-distance home-beacon
   anchored the Wawa in place). The intrinsic driver free-roam harnesses; also a trap when the landmark is
   off-route.
5. **Repetition / mode-collapse.** Under the no-context, fresh-each-turn loop the model repeats itself blind to
   doing so (the "Twinkle" hum fixation). Cured by surfacing recent actions (`-recent-log`), not by blocking —
   awareness, not prohibition, changes the choice.
6. **Satisfices, does not optimize.** With hidden magnitudes it rotates small lifts and will not min-max; takes a
   good-enough action rather than the best. Seen in the spirit/expression work.

**Related, but a training-stance not a movement bias:** **operator-stance vs agent-stance** — Gemma reasons as an
assistant about "the user," the Claude models and Qwen inhabit the Wawa first-person (Part C). This tracks
training lineage, is near-binary, and is the one "bias" a scaffold (first-person framing) might flip, unlike the
movement biases which are closer to capability.

**Design corollary:** the scaffold wins that worked are each a counter to one of these — `crossobj` counters (2);
`-recent-log` counters (5); the arrival-cue / `-backpack` key-visibility counter state-tracking doubt (a
metacognitive cousin). The ones with no scaffold fix yet (the north bias (1), satisficing (6)) are the open design
targets.

---

## Design directions (open, 2026-12-06)

Directions not decisions — captured so the conversational thinking survives a compact; future-you resumes rather
than re-derives. Two buckets: **design around the limits** (A, D) and **measure a bias cleanly** (B, C). Keep
them from co-varying in a single run.

### A. Extensible objective scaffold — area-based (hard) + offered (soft)

The `crossobj` win generalized two ways:

- **Hard / area-based decomposition.** Stop hardcoding "the crossing." Treat the map as **regions + connectors**
  (choke points between areas); the objective system hands the agent the next connector-waypoint toward the
  region the goal is in. Hierarchical pathfinding / waypoint graph — how games scale it — and it drops onto
  **random bigger maps**: generate → find regions + connectors → objective = "reach the connector to the next
  region, then the goal." The engine supplies the decomposition (the executive step the model won't self-invoke);
  the area-graph *is* the plan, fed one waypoint at a time.
- **Soft / offered objective (a NEW rung on the agency ladder).** Between auto-inject (engine forces) and
  self-invocation (model generates, fails) sits **accept-an-offer**: "you are at the water; set *find a crossing*
  as your objective? (your current one queues)." Accepting is *recognition*, which LLMs do well, vs *generation*,
  which they fail — so it may work where self-invocation didn't, and it is cheaper and more honest (the model
  owns the choice). Cautions: the offer's **wording determines acceptance** (the 23%-miss affordance lesson —
  frame it for uptake, standardize one verb "set as objective"); the mission-queue already supports push+restore;
  and note the engine still does the *detection* (a fuller test makes it a standing menu so the model must
  *select + time* it — harder). **Open Q: does accept-an-offer succeed where self-invocation failed?**

### B. Free-roam as the self-direction + clean bias probe

- Objective = **"explore"** only. The **world narrates affordance-tips on discovery** ("you found a river, there
  might be a crossing") — the world becomes the hint source; the model may or may not act on them.
- **Allow the model to set an objective at any time** ("when you have a plan, set an objective for yourself so it
  is not lost next turn"). **Probe: is it ever used spontaneously?** Prediction, from everything so far: rarely or
  never (the won't-self-invoke finding) — but a null is a result, and it is the cleanest test of self-directed
  planning/memory under no-context.
- Free-roam also isolates the **directional bias** from the goal-gradient (no goal → drift direction is a direct
  readout). Combine with C's randomized-north to separate label-bias from render-bias.

### C. Direction representation — the smuggled compass

N/S/E/W plus row-1-at-top render bake in **north = up = forward**, a heavy training prior; we never say "you have
a compass." To make the world generic *and* dissect the bias:
- **Randomize which rendered direction is "north" across runs** — the clean disentangler: does the lean follow the
  *label* (linguistic) or *up-in-the-render* (structural)?
- **Egocentric directions** (forward/left/back/right relative to facing) remove the absolute frame but reintroduce
  a heading state (which the model handled badly — the held-heading ruts). Bigger change, own failure mode.
- Expect residual bias even renamed (the prior is deep, like a tip people have all heard); the point is to measure
  *how much* is linguistic vs structural. **Keep separate from A** — a representation change and a scaffold change
  in one run is unattributable.

### D. Prompt → tool-ification (a research program, not just hygiene)

Move per-tool *how-to* out of the monolithic system prompt into **tool descriptions** (the decision surface the
model reads when choosing a tool); keep only cross-cutting identity/discipline in a minimal prompt (the memory
self-model, "recall before you act"). **Not a net reduction — an *exchange*** (prompt prose → tool instructions),
with standardized verbs across both. The leaner prompt is a side effect (also cuts input cost + small-model
distraction), not the goal. The three questions this tests (Daniel's framing):
1. **Imperative instructions (to use the tools) > prose / soft orders?** A/B the same guidance, imperative vs
   prose, measure tool-use compliance.
2. **Do models prioritize tool-embedded instructions over prompt instructions?** Hypothesis: yes — using a tool
   correctly is "vital"/structured, so the model may attend to tool-description instructions more. Clean A/B: the
   *same* instruction in the prompt vs in the tool description, compliance measured. (Partly evidenced already:
   llamingo's tool-hinting shapes small-model routing.)
3. **How far does tool-ification go — how many tools?** Bounded by the SELECT layer: fewer, broader,
   sharply-differentiated tools win (too many similar tools → selection errors — [[tool-use-is-a-stack]] /
   mcp-server-standard). So the real question is the **granularity sweet spot** where per-tool guidance is captured
   *and* selection stays clean — not "tool-ify everything" (which eventually hurts).

---

## Why this program: tools and memory as the thesis (2026-12-06)

The *why* under the design directions, and the center of the whole experiment.

**Capability = a reasoning core × what you bolt onto it.** A model with good tools is a person with tools; the
same model bare-handed is not. So the measurable question is the DELTA — how much a model gains from tools, and
from memory — and the cross-model ladder (Gemma/Haiku below the floor, Qwen/Opus above) is the first real
measurement: **the gain is reasoning-gated.** Opus extracts far more from the *same* Khipu/recall than Gemma does
(it curates richer notes, recalls just-in-time, commits against the gradient). Same extras, different multiplier
captured. This is the architecture thesis in its sharpest, testable form: intelligence as reasoning × usable
extras, not scale.

**Two pillars:**

1. **Tools (do things).** How much can a model gain from tools — *if* it reasons well enough AND the tools are
   made usable? Usability is not a given: verb/noun consistency, affordance framing, one-word-per-concept (the
   tool-use stack; mcp-server-standard §8). The person-with-tools image is the claim; `tool-ification` (Design
   direction D) is how we realize and measure it. The gain has a ceiling set by the select layer — fewer, broader,
   sharper tools win.

2. **Memory (preserve + retrieve, across the context wipe and across sessions).** A faculty models are NOT really
   trained for — unlike tools, which are increasingly in training — so memory-use is *more* reasoning-gated and
   *less* native. A new-type memory: shared across sessions, with search, tags, salience (the Khipu /
   associative-memory-MCP — the hippocampus the thesis predicts). **Expectation, tied to the ladder: frontier
   models (Opus) will use it well; Gemma only limitedly.** Closest existing analog: the memory Claude Chat has,
   and the `.md` files in Claude's `.claude/` directory (an external, model-authored store it already curates).
   The sharp experiment: **give Opus a memory-MCP + "store all you want to preserve here" and watch what it
   does** — does it spontaneously curate a rich, retrievable external memory (the way it already wrote a better
   PIN note than Haiku), and would a *shared* one let one session hand another what we now pass in files? That is
   the memory-mcp premise, and it is the frontier end of the same reasoning-gated-extras curve.

The sovereignty note (vs baked-in memory like Qwen4's Engram): this external memory is editable, inspectable, and
shareable across sessions — properties a trained-in store structurally cannot have. Same direction the field is
moving (capacity decoupled from compute), different locus (user-owned).
