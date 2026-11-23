# Mushuk Pacha

*Kichwa: "new world / new era."*

A small language model (Gemma-12B, served locally via llama.cpp) is dropped into a seeded, turn-based world
as a newborn agent, with an **associative memory called Khipu**. The question: **can a small *local* model
*develop* — accrete capability through memory and experience — rather than needing scale?** It is the
architecture-as-intelligence thesis made buildable and falsifiable, grounded in MIT's *"Is this machine
playing?"* (arXiv:2610.07130) and its delete-a-note memory ablation.

This repository is the **code**. The **design, rationale, ethics, and build plan live in the homelab docs**
(not here):

- `runbooks/mushuk-pacha-build-plan.md` — the phased build plan (start here)
- `runbooks/small-model-development-experiment.md` — full design, theme, gate, speculative outcomes
- `runbooks/associative-memory-mcp.md` — the Khipu design (→ MCP after the experiment)
- `architecture-thesis.md`, `references/is-this-machine-playing-2026.md`

## Shape

Mushuk Pacha is **not a chat client** — it is a **world engine + turn-runner**. The *engine* composes each
"user turn" (the agent's local, egocentric view + a shuffled action menu + the 3 closest Khipu memories); the
model's "reply" is a **tool call** the engine adjudicates. There is no human in the conversational loop during
a run — you are an observer. The core (world, adjudicator, Khipu, prompt assembly) is pure, testable Go; the
model call is the one thin edge (`internal/turn`), tested GPU-free against a fake llama-server
(`internal/lcpptest`).

It reuses the llaminGO Go core (`internal/backend`, `internal/lcpptest`); see NOTICE.

## Status — Phase 0

Proving the pipe to the model and de-risking tool-calling. Not yet a world.

```sh
# point at your llama.cpp / Taita endpoint (default: http://localhost:8080)
export MUSHUK_URL=http://yuki:8788
# export MUSHUK_TOKEN=...        # if the gateway is auth-fronted

go test ./...            # GPU-free: the whole engine path via internal/lcpptest
go run ./cmd/mushuk hello       # stream a one-line reply — prove the pipe
go run ./cmd/mushuk toolcheck   # confirm the model emits a parseable tool_call
```

## License

MPL-2.0 (see LICENSE). Vendored llaminGO packages are MPL-2.0; see NOTICE.
