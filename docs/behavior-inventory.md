# Mushuk Pacha — behavior inventory

A code-grounded map of what the engine **actually does**, kept next to the code so it
versions with it (a mechanism change updates this file in the same commit). Purpose:
catch drift between intent and behavior.

Last audited: 2026-11-30, after the **3-pillar redesign** (missions/objectives, intentional
memory, auto-inject removed, flag cleanup).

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
- Always: `move`, `rest`, `eat`, `read`, `set_heading` (unless `-no-heading`); `sleep`/`wait` (move/eat drop out at night).
- Khipu on: `remember_here`, `recall_nearby`, `recall` — the only path to memory.
- Quest (`IsQuest`): `check_terminal` (on device, unchecked), `unlock` (on device + key + not unlocked).
- Backpack: `pick_up`, `discard`, `check_backpack`, `save_item_info`.

## Memory
- **No auto-inject.** Nothing surfaces. (`Surface`/`cue` are gone from the percept.)
- **Recall:** `recall(query)` → top-3 by meaning; `recall_nearby` → adjacent remembered places; a recall is carried 1 turn forward (`You recently recalled:`).
- **Writes:** `remember_here`, `save_item_info`. (No `set_goal` — missions replaced it.)
- **No auto-encoding** of the device/PIN or places — the Wawa must store deliberately.

## Missions / objectives (`mission.go`)
- `MissionLog`: one active mission; first discovered auto-activates; completing an objective reveals the next; finishing the last completes the mission and auto-chains the next **MAIN** pending one (side missions are picked).
- The quest = one mission "Unlock the strange device", objectives [fetch key → return & unlock]. `check_terminal` discovers it; key-pickup completes objective 1; `unlock` completes the mission.
- Direction per objective = `world.BearingLine(target)` (direction + distance, no route).
- Recorded in `trace.world.mission` (active mission ID).

## Quest mechanics
- `check_terminal`: **first** check reveals the PIN once + discovers the mission; a **re-check** reminds a code exists but **never re-reveals it** (decision 1b). The PIN is **not auto-stored** — remember it or lose it.
- `unlock`: correct PIN at the device with the key → success.
- key-as-item (quest + backpack): the key must be picked up; `hasKey` ⇔ key in pack.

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

**Remaining / watch:**
- **Config-drift guard** — pin the canonical command (above); a missing `-temp 1.0` / `-world quest` silently changes the experiment.
- **Dead helpers** left defined-unused (`autoNoteTerminal`, `homeVectorLine`, `journalPlace`, `cue`, Runner `commitName/commitLabel`) — harmless, remove in a later tidy.
- **Fresh baseline** — removing auto-inject reset the experimental baseline; all prior findings were "the ambient era." The new system is the honest-memory world (the #1 experiment); re-baseline the roster under it.
- **Inti** — a mission/objective panel (the viewer shows `trace.world.mission`; a dedicated panel is pending).
