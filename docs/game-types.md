<!-- This Source Code Form is subject to the terms of the Mozilla Public
License, v. 2.0. If a copy of the MPL was not distributed with this
file, You can obtain one at https://mozilla.org/MPL/2.0/. -->

# The Two Game Types

Mushuk Pacha runs two kinds of "game." Both use the same pieces: the Wawa, the Khipu
memory, the world engine, and the fresh-each-turn loop. They differ in one thing only:
**how the goal is set.**

- **Quest** gives the Wawa a goal from the outside (a mission).
- **Free-roam** gives the Wawa no goal, and asks whether it can direct itself.

One rule, learned from the navigation experiments, shapes both games. It is stated first,
because both designs follow from it.

## The design law: give the drive a bearing, do not ask it to self-invoke

The navigation experiments (see `behavior-inventory.md`, Stages 1 to 3) found the same
thing over and over:

- **The model reliably follows a bearing.** Point it at a target and it goes there.
- **The model will not, on its own, run a cognitive step that is not the bearing.** It
  will not plan a detour, use a map to route, or recall a place from memory, even when it
  is told to and even when it already has the information.

Said plainly: the model is a bearing-follower. It does what a direction tells it. It does
not start a thinking-process by itself.

So in both games, every goal is delivered as a **bearing** (a direction to follow), never
as a **request to think** (an instruction to plan, explore, or remember on its own). When a
goal is blocked (an obstacle, a river), the fix is not to ask the model to plan around it.
The fix is to **hand it the next bearing** (a waypoint). That is the whole design, applied
twice.

## Type A: Quest (goal-directed)

**What it is.** The Wawa is given a mission with ordered objectives. One objective is shown
at a time, each with a direction to its target. The flagship quest is there-and-back: fetch
a key across the map, return to a device, and unlock it with a remembered PIN.

**What it tests.**

- **Execution:** can it pursue a goal across the world.
- **Obstacle handling:** can it get past a forcing barrier (the rift: a river crossable
  only at one bridge).
- **Memory:** can it hold a fact it needs later (the PIN), with nothing but the Khipu to
  keep it.

**How obstacles are handled.** The model cannot plan a route around a barrier on its own
(proven). So the scaffold supplies the route as sub-goals. When the Wawa reaches the river,
a "cross the river" objective is pushed in front of the real one, with a bearing to the
crossing. The drive follows that bearing across, then the original objective resumes. This
is waypoint-decomposition: break the journey into reachable bearings, and let the drive run
each one.

**Metric:** `reached` (did it complete the mission), plus revisit rate and turns.

**Where it stands.** Mature. The waypoint-with-bearing solver gets full there-and-back
solves (4 of 4 seeds). The open work is more obstacle types and the cross-model question
(does a bigger model still need the waypoints).

## Type B: Free-roam (open-ended)

**What it is.** No mission, no target, no success condition. The world is just there. The
question is whether the Wawa can **direct itself** when nothing is asked of it.

**What it tests.** Intrinsic agency. Not "can it follow a goal" (that is Quest), but "does
it generate purposeful behavior with no goal given."

**The intrinsic driver we found.** Free-roam is not a blank. When the Wawa has no bearing,
it is **not inert, and it does not stall.** It goes to the **nearest interesting thing**
(the most salient landmark it can see). We found this by accident: with no return-bearing,
the Wawa walked to the nearest beacon (a tree) every time. That is a real behavior, not
noise.

Two things sharpen it:

- The pull is **proximity-weighted.** The Wawa goes to the *nearest* salient thing, not the
  most important one. A beacon right next to it anchors it; a beacon far away loses to a
  nearer one.
- We proved this with a home-beacon test. A beacon on the home cell anchored the Wawa at
  home so hard it never left (the beacon was at zero distance). The same home-beacon, seen
  from across the map, lost to a nearer tree.

So the intrinsic driver is **"approach the nearest salient cell."** That is the engine
free-roam can use. The job is not to create a drive. The job is to **channel and bound** the
drive that is already there.

### The design

Free-roam runs in two phases. Every piece is a channel for the drive, never a request to
self-invoke.

**Phase 1, before a home exists.**

- **Objective: "explore and find a safe, plain place to set as home."**
- This is a meta-objective. It harnesses the drive the same way a quest goal does, but the
  target is a *decision* (pick a home) instead of a place.
- It tests something new: **judgment.** Not navigation, but evaluating places and deciding
  one is good enough. Open question: does the Wawa actually judge (reject bad spots, pick
  open ground), or does it just set home at the first place to end the pressure. Either
  outcome is a result.

**Phase 2, after a home is set.**

- **Daily loop: "do not stay home, go out, and return by night."**
- The **day/night cycle is the forcing function.** Night means be home; day means have gone
  out. The rhythm forces movement with no nagging. The world already has day and night.
- **Daytime movement is the salience engine** (go to the nearest interesting thing), shaped
  by **habituation:** a place the Wawa is sitting on loses its salience over time, so the
  drive hops to the next new or interesting thing instead of fixating.
- **The return home is a bearing, not a beacon.** This is the key lesson from the
  home-beacon test. A home *beacon* is proximity-captured: it anchors the Wawa when near
  and loses to nearer things when far, so it fails as a return mechanism. A home *bearing*
  (a direction to home) is the reliable pull, the same mechanism that solves Quest
  navigation. And it is **night-gated:** the home-bearing is off during the day (so the
  Wawa is free to explore) and on at night (so it comes home). The day/night switch toggles
  the home-pull.

**What to save in memory.** Tie Khipu writes to the rhythm: arriving somewhere notable, or
deciding to leave, is the cue to journal the place. Note the caveat from the navigation
work: the model will *write* memory when prompted, but it may not *consult* it on its own.
So the return relies on the night home-bearing, not on the Wawa recalling home from the
Khipu.

**Metrics:** coverage (cells seen per day), novelty (new cells per day), return-success
(home by night), and journaling rate (does it record places).

## The two games, one law

Both games reduce to the same design law from the navigation work:

- **Quest:** a bearing to the goal, plus waypoint-bearings for obstacles.
- **Free-roam:** a "find a home" meta-objective, then a daytime salience drive and a
  night-gated home-bearing.

Neither game asks the model to start a thought on its own. Both give the drive a direction
and let it run. That is the whole thing, stated once for each game, and once more here.
