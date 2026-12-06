# CLAUDE.md — Mushuk Pacha (archived)

**This repository is archived and unmaintained.** It is a failed experiment — read `README.md`
for the honest post-mortem before doing anything here. This file orients a future session; it is
not a build plan.

## The one guardrail

Do **not** try to make the original result happen here. Mushuk Pacha set out to test whether a
small *local* model could develop through an associative memory (the **Khipu**); it couldn't,
because memory-use is reasoning-gated and a 12B sits below the floor where a model self-invokes a
memory. The memory idea moved on to a **separate, not-yet-built memory-MCP** aimed at a frontier
model. If a request sounds like "revive the Khipu / test memory development here," the answer is
that this is the wrong instrument — point it at the memory-MCP effort instead.

## What's here

- `README.md` — the post-mortem and the surviving lessons (start here).
- `docs/behavior-inventory.md` — the dated lab notebook: the real record. A code-grounded map of
  what the engine actually did, the cross-model findings, the biases catalog, and the (unbuilt)
  design directions. This is the substance; the code is scaffolding under it.
- `docs/game-types.md` — the world variants.
- `internal/` — the engine: world + adjudicator + Khipu + prompt assembly, **pure, testable Go**.
  `cmd/mushuk` — the CLI. One model-facing edge, tested GPU-free against a fake llama-server.
- `runs/` — gitignored; the experiment outputs lived locally and are archived off-repo (OneDrive),
  never in git.

## If you do run it (historical)

```sh
export MUSHUK_URL=http://localhost:8080   # a llama.cpp server
go test ./...                              # GPU-free, the whole engine path
go run ./cmd/mushuk run -world quest -backpack -think on -temp 1.0 -turns 160 -seed 1 -dir runs/demo
```

GPU-free tests are the contract; a model endpoint is only needed for a live run. Built on the
(also-archived) llaminGO core — see `NOTICE`. MPL-2.0.

## What survived, in one line

The exported win is the tool-affordance / tool-use-is-a-stack lesson (now a build standard for the
author's MCP servers): a tool's wording is its decision surface, and a small local model is the
instrument that reveals where that surface is unclear. Everything else is in the README.
