# Benchmarks & `delegate-mcp doctor` Plan

This document outlines the planned evaluation and self-test tooling for `delegate-mcp` so both maintainers and end users can verify model quality, track regressions across releases, and compare local models or gateway configurations objectively.

---

## 1. User-Facing Self-Test: `delegate-mcp doctor`

A zero-network, ~30-second built-in subcommand (`./delegate-mcp doctor`) backed by small embedded fixtures (`//go:embed`) that tests whatever endpoint and model are configured in `config.json`.

### Checks
1. **Endpoint & streaming health** — Verifies reachability, SSE framing, `finish_reason`, and token usage reporting.
2. **Exact `path:line` citation accuracy (`repo_scout`)** — Feeds a small embedded multi-file fixture and verifies cited line numbers and exported symbols exist verbatim (no invented functions or shifted lines).
3. **Missing-context discipline (`trace_flow`)** — Intentionally omits one referenced helper from `sources` and verifies the model reports the gap cleanly instead of hallucinating `<function_calls>` or `<tool_call>` blocks.
4. **Clean `code_only` formatting (`test` / `helper_draft`)** — Verifies syntactically clean code output without stray prose or broken fences.
5. **Throughput & latency** — Measures time-to-first-token (TTFT), completion `tok/s`, and total wall-clock time so users know whether their local GPU/quantization is fast enough for interactive delegation.

### Output
Prints a concise scorecard (`PASS` / `WARN` / `FAIL`) per check plus an overall recommendation (e.g., ready for all tasks vs. best limited to summaries/logs). Supports `--json` for CI or automated logging.

---

## 2. Running Open-Source Repo Benchmark Suite (`bench/`)

A reproducible benchmark harness for maintainers to measure real-world **tokens saved, compression ratio, accuracy, and latency** before releases or when evaluating new local models.

### Design Principles
- **Pinned commit SHAs:** Every target open-source repository is cloned and checked out to a fixed commit SHA so results stay apples-to-apples across models, quantizations, and `delegate-mcp` versions.
- **Three-way comparison:**
  1. `full` — Primary agent + `delegate-*` skills + `delegate-mcp`
  2. `mcp-only` — Primary agent + `delegate-mcp` (no skills)
  3. `neither` — Primary agent baseline (no delegation)
- **Representative multi-language targets (pinned SHAs to be locked on first run):**
  - **TypeScript:** e.g., `colinhacks/zod` (type-heavy library, `repo_scout` + `trace_flow` + `test_cases`)
  - **Go:** e.g., `go-chi/chi` or `spf13/cobra` (middleware/CLI routing, `trace_flow` + `invariant_audit`)
  - **Python:** e.g., `encode/httpx` (async client, `repo_scout` + `diff_review`)
- **Fixed prompt suite:** Read-only scouting, flow-tracing, invariant-audit, and log-triage prompts stored under `bench/prompts/` with deterministic spot-check assertions (known entry points, expected `file:line` anchors, zero hallucinated tool calls).

### Metrics Recorded Per Run
- Primary agent uncached input tokens, cached read tokens, output tokens, turns, and wall-clock time
- Local helper prompt tokens, completion tokens, `source_chars -> result_chars` compression ratio, and `ok` / `failed` / `retry` counts (pulled directly from `delegate_log.db`)
- Skill auto-trigger rate (whether the primary agent loaded the matching `delegate-*` skill without explicit prompting)

### Running History
Store aggregate summary tables (CSV/Markdown — no raw private transcripts) under `bench/history/` keyed by `date`, `delegate-mcp` commit, primary agent/model, and local model/quantization so regressions show up immediately.

---

## 3. Future Gateway Routing Eval

Once `config.json` adds optional local gateway / multi-model routing (e.g., routing `low` tasks like `grep_summary`/`log_summary` to a fast small model and `high` tasks like `code_edit`/`refactor_extract` to a stronger model), the exact same pinned benchmark suite and `delegate-mcp doctor` checks will validate each tier before promoting a routing profile.
