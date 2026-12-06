# Mushuk Pacha — archived

*Kichwa: "new world / new era."*

> **Status: archived. A failed experiment.** It never answered the question it was built to
> answer, and over ~two weeks it drifted from a memory experiment into a study of model
> navigation and behavior. The code runs and the tests pass; the thesis it was meant to test
> remains **untested here**. This README is the honest post-mortem. The surviving lessons are
> below and in [`docs/behavior-inventory.md`](docs/behavior-inventory.md).

## What it set out to do

A small language model (Gemma-12B, served locally via llama.cpp) is dropped into a seeded,
turn-based world as a newborn agent, with an associative memory called **Khipu**. One
falsifiable question:

> Can a small *local* model **develop** — accrete capability through memory and experience —
> instead of needing scale?

Intelligence-as-architecture, made buildable: give a weak model a good external memory and see
whether experience compounds. Grounded in MIT's *"Is this machine playing?"* (arXiv:2610.07130)
and its delete-a-note memory ablation.

## Why it failed

The thing being measured — development driven by memory — requires the model to *choose to
store* and *choose to recall*: to **self-invoke** the memory as part of its own reasoning. Small
local models don't reliably do that. **Memory-use is itself reasoning-gated**, and a 12B sits
below the threshold where it happens unprompted.

So the instrument could not exercise the dependent variable. The Khipu was built and tuned (encode
reliability went 77% → 100% once the store was framed as a general fact-store rather than
place-only — itself a finding, below), but it was never stress-tested as a *development substrate*,
because the model would not drive it hard enough to compound anything. The ablation that was the
whole point — delete a note, measure the loss — had no robust signal to ablate.

With the memory signal out of reach, the measurable signal migrated to what the instrument *could*
show: how the model moved through the world. The project drifted — across the Khipu, missions,
backpacks, a day/night body loop, and finally a four-model navigation study — accruing real
observations about model *behavior* while quietly abandoning the original question. That drift is
the failure: an honest experiment would have found a harder instrument, or declared the memory
question unanswerable here, sooner than it did.

## What survived

Lessons that are real, stated without inflation:

1. **Tool affordance is a measurable behavior, and a small model is the instrument that reveals
   it.** A fact stored in a tool labelled *"remember this place"* missed 23% of the time — the 12B
   was *correctly* declining to misuse a place-only tool for a fact. Reframing the tool *"remember
   something — a fact, a code, a place"* took it to 100%, model unchanged. Generalized: tool use is
   a stack (trigger → select → parameterize → interpret); benchmarks grade only the schema layer;
   small models fail at the top. This is the one lesson that exported cleanly — it is now a build
   standard for the author's MCP servers. (Probably not novel to the field; it was earned
   empirically here.)

2. **Capability = reasoning × usable extras, and the gain is reasoning-gated.** Across four models
   (Gemma-12B, Claude Haiku, Qwen3-27B, Claude Opus) two axes separated cleanly:
   - **Stance** tracks *training*: Gemma reasons as an assistant about "the user"; the Claude models
     and Qwen inhabit the character first-person. Near-binary, follows lineage.
   - **Navigation self-invocation** tracks *reasoning capability*: Gemma and Haiku never solve a
     forcing detour; Qwen solves it only when the path aligns with the goal; Opus commits against
     the goal-gradient and recovers.

   Opus extracts far more from the *same* memory and tools than Gemma does — same extras, different
   multiplier. That delta is the architecture thesis in its sharpest testable form: intelligence as
   reasoning × usable extras, not scale.

3. **You cannot test a faculty on an instrument that will not invoke it.** The methodological core
   of the failure — and the one result that points somewhere: the memory question belongs on a
   *frontier* model that self-curates an external store, not on a 12B. (See "What this is not.")

4. **A reproducible behavioral curiosity:** a small "north/up" movement bias layered on a stronger
   direction-symmetric goal-gradient capture — both characterized, and the north bias shown to be
   *floor-gated* (it appears only in models good enough to cross at all; below that floor the
   failure is symmetric with no directional lean). Minor, but clean and flip-confirmed.

The detail behind all of these — commands, seeds, per-model runs, the full biases catalog — is the
dated lab notebook in [`docs/behavior-inventory.md`](docs/behavior-inventory.md).

## What this is not

This is **not** the associative-memory service the Khipu was a prototype of. That idea — a shared,
searchable, salience-weighted external memory for a model that can actually use one — lives on as a
**separate, not-yet-built effort** aimed at a frontier model. Mushuk Pacha is the dead end that
taught *where to point that effort*: at a model above the reasoning floor, not below it. Do not
resurrect this repo expecting the memory result; it is not reachable from here.

## The code (historical)

A world **engine + turn-runner**, not a chat client. Each turn the engine composes the agent's
egocentric view + a shuffled action menu + the closest memories; the model's reply is a tool call
the engine adjudicates. No human in the loop during a run — you are an observer. The core (world,
adjudicator, Khipu, prompt assembly) is pure, testable Go; the one model-facing edge is tested
GPU-free against a fake llama-server. Built on the (also-archived) llaminGO core; see `NOTICE`.

```sh
export MUSHUK_URL=http://localhost:8080   # a llama.cpp server
go test ./...                              # GPU-free: the whole engine path
go run ./cmd/mushuk run -world quest -backpack -turns 160 -seed 1 -dir runs/demo
```

## License

MPL-2.0 (see `LICENSE`). Vendored llaminGO packages are MPL-2.0; see `NOTICE`.
