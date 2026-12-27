# Delegate Helper MCP Server (`delegate-mcp`)

A single-binary, zero-dependency Go MCP server (`delegate-helper`) that lets coding agents offload bulky reads, log triage, repo scouting, unit tests, docs, schemas, and bounded code drafts to any local OpenAI-compatible chat completions endpoint (llama.cpp, Ollama, vLLM, LM Studio, etc.).

- **Single static binary (`CGO_ENABLED=0`)** — runs on **Linux, macOS (Intel & Apple Silicon), and Windows** with no runtime dependencies (no Go, Python, or Node required at runtime).
- **Strictly read-only helper** — the primary agent always owns project edits, approvals, and running your repo's compiler/tests inside its own sandbox.
- **Built-in SQLite WAL logging + live web dashboard** — tracks running stats, estimated tokens saved, live in-flight streaming output, and success/failure logs across all agent harnesses.
- **Cross-process concurrency & cooldown** — coordinates `DELEGATE_MAX_CONCURRENCY` and circuit-breaker cooldowns across multiple `stdio` MCP sessions via SQLite leases.

---

## Why?

Usage limits on $20-tier coding plans (Claude Code, Codex, etc.) are easy to hit once an agent starts reading whole directories, combing through verbose test/build logs, or drafting repetitive boilerplate. At the same time, local models have gotten capable enough to handle a lot of that grunt work.

`delegate-mcp` offloads high-context, lower-reasoning tasks (repo scouting, log summaries, diffs, unit test/doc drafts) to a local model so only compact, distilled results enter the frontier model's context window.

- **What it saves:** In early daily use, bulky read/summary calls see up to ~20× fewer tokens returned to the primary agent, adding up to roughly **5–10% overall token savings** (and millions of read tokens kept out of active context). Even with prompt caching, keeping raw logs and multi-file reads out of the main context delays compaction and stretches rate limits—and provides a buffer if caching economics change.
- **The trade-off:** Delegated calls typically add ~20–30 seconds of latency compared to letting the frontier model do everything directly, in exchange for putting idle local hardware to work.
- **Where it's going:** This is a v1 starting point toward more hybrid and open-weights setups—e.g., pairing a strong hosted open model in a harness like Pi with local models handling the bulk context work.

---

## Quick Start

### Option A: Prebuilt Binary + Interactive Setup (Recommended)

Prebuilt static binaries for **Linux (`amd64`/`arm64`)**, **macOS (`amd64`/`arm64`)**, and **Windows (`amd64`)** are published on the GitHub Releases page—no Go, Python, or Node installation required.

1. Download the binary for your OS/arch from GitHub Releases (or clone this repo).
2. Run the interactive setup script to choose which coding agents to configure (Claude Code, Antigravity, Codex, OpenCode) **or** print manual config snippets without editing any files:

```sh
bash scripts/setup.sh
# Or print manual setup snippets only:
bash scripts/setup.sh --manual
```

### Option B: Build from Source

Requires Go 1.26+ at build time only:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o delegate-mcp .
```

To build all cross-platform release binaries and `SHA256SUMS.txt` into `dist/` (ready for `gh release create`):

```sh
bash scripts/release.sh
```

### 2. Start your local OpenAI-compatible model server

By default `delegate-mcp` connects to `http://127.0.0.1:8080/v1/chat/completions`. Override with `DELEGATE_CHAT_URL` and `DELEGATE_MODEL` if your server runs on another port (e.g. Ollama on `http://127.0.0.1:11434/v1/chat/completions`).

### 3. Register `delegate-helper` in your agent harness

No environment variables, ports, or model names are needed in any agent config—`delegate-mcp` reads `config.json` from the same folder as the binary (hot-reloaded automatically on edit).

#### Claude Code / Antigravity / Cursor / Windsurf (JSON)
```json
{
  "mcpServers": {
    "delegate-helper": {
      "command": "/path/to/delegate-mcp",
      "args": []
    }
  }
}
```
*(In Antigravity, put this in `~/.gemini/config/mcp_config.json`.)*

#### Codex (`~/.codex/config.toml`)
```toml
[mcp_servers.delegate-helper]
tool_timeout_sec = 315
command = "/path/to/delegate-mcp"
args = []
```

#### OpenCode (`~/.config/opencode/opencode.json`)
```json
{
  "mcp": {
    "servers": {
      "delegate-helper": {
        "type": "local",
        "command": ["/path/to/delegate-mcp"]
      }
    }
  }
}
```

### 4. Install the skills

Symlink (or copy) each directory under `skills/delegate-*` into your harness's global skills folder, then restart your agent session:

```sh
# Antigravity
mkdir -p ~/.gemini/config/skills
for d in skills/delegate-*; do ln -sfn "$(pwd)/$d" "$HOME/.gemini/config/skills/$(basename "$d")"; done

# Claude Code
mkdir -p ~/.claude/skills
for d in skills/delegate-*; do ln -sfn "$(pwd)/$d" "$HOME/.claude/skills/$(basename "$d")"; done

# Codex
mkdir -p ~/.codex/skills
for d in skills/delegate-*; do ln -sfn "$(pwd)/$d" "$HOME/.codex/skills/$(basename "$d")"; done

# OpenCode / cross-harness standard
mkdir -p ~/.agents/skills
for d in skills/delegate-*; do ln -sfn "$(pwd)/$d" "$HOME/.agents/skills/$(basename "$d")"; done
```

*(Tip: On Claude Code, run `/skills` to verify all 6 `delegate-*` skills loaded. If your Claude Code build ignores symlinked directories, copy them instead of symlinking.)*

### 5. Launch the live web dashboard (optional)

```sh
./delegate-mcp dashboard
```

Open `http://127.0.0.1:8787` to view:
- **Running Stats** — total/ok/failed calls, success rate, estimated tokens saved, compression ratio, and average latency
- **Active Message Viewer** — in-flight helper calls with live elapsed timer, source files, instructions, and streaming output
- **Success & Failure Log** — filterable by status (`All`, `Running`, `OK`, `Failed`) and task, with click-to-inspect full instructions, responses, and error messages
- **Stats by Task** — per-`task_type` breakdown

The dashboard reads the shared SQLite WAL database (`delegate_log.db`) and is completely independent of your `stdio` MCP sessions—starting or stopping it never interrupts running agents.

---

## Skill Groups and Tasks

The repo ships with **6 non-overlapping skills** covering **24 `task_type`s** under `skills/`:

| Skill folder | Tasks (`task_type`) | Thinking (`effort` / budget) | `max_tokens` |
| --- | --- | --- | ---: |
| `skills/delegate-search-logs/` | `grep_summary`, `log_summary`, `triage`, `snapshot_diff` | `low` / `512` | `16384` |
| `skills/delegate-repo-review/` | `repo_scout` (`low`/512); `trace_flow`, `invariant_audit`, `diff_review` (`medium`/512) | `low`–`medium` / `512` | `16384` |
| `skills/delegate-tests/` | `fixtures`, `test_cases` (`low`/512); `test`, `test_migrate` (`medium`/2048) | `low`–`medium` / `512`–`2048` | `16384`–`32768` |
| `skills/delegate-docs/` | `docs`, `docstrings`, `changelog` (`low`/512); `migration_notes` (`medium`/512) | `low`–`medium` / `512` | `16384`–`32768` |
| `skills/delegate-data-schemas/` | `schema_draft`, `data_transform`, `sql_draft`, `i18n_sync` | `low` / `512` | `32768` |
| `skills/delegate-code-edit/` | `helper_draft`, `codemod` (`medium`/2048); `code_edit`, `refactor_extract` (`high`/4096) | `medium`–`high` / `2048`–`4096` | `32768` |

### Tool parameters (`delegate_task`)
- `task_type` *(required)* — one of the 24 tasks above
- `instructions` *(required, 1–4,096 chars)* — concrete task instructions
- `sources` *(optional, up to 12 files)* — repo-relative paths with optional inclusive 1-based `start`/`end` lines (log/diff tasks also accept `.log`, `.txt`, `.diff`, `.patch` files in the OS temp directory)
- `context` *(optional)* — inline context (combined `sources` + `context` cap: `262,144` chars)
- `search` *(optional, `grep_summary` only)* — literal substring filter applied locally before inference
- `output_format` *(optional, default `code_only`)* — use `markdown` to preserve code fences
- `answer_words` *(optional, 50–4,000)* — soft length target for summaries/reviews/traces
- `report` *(optional, default `false`)* — returns JSON with `call_id`, token counts, char counts, and `elapsed_ms`
- `retry_of` *(optional)* — previous `call_id` when retrying a call

---

## Configuration

Copy [`config.example.json`](./config.example.json) to `config.json` in the same folder as the `delegate-mcp` binary (or let `scripts/setup.sh` create it for you; override path with `DELEGATE_CONFIG`). Changes to `config.json` are **hot-reloaded automatically** on the next call across all running agent harnesses—no restarts or edits to harness configs required:

```json
{
  "endpoint": "http://127.0.0.1:8080/v1/chat/completions",
  "model": "local-helper",
  "timeout_seconds": 300,
  "max_concurrency": 3,
  "cooldown_seconds": 60,
  "allowed_roots": [],
  "dashboard": {
    "host": "127.0.0.1",
    "port": 8787
  }
}
```

Optional environment variable overrides (mainly for CI/tests):

| Environment variable | Default (`config.json` key) | Description |
| --- | --- | --- |
| `DELEGATE_CONFIG` | `<binary-dir>/config.json` | Explicit path to `config.json` |
| `DELEGATE_CHAT_URL` | `http://127.0.0.1:8080/v1/chat/completions` (`endpoint`) | OpenAI-compatible chat completions endpoint |
| `DELEGATE_MODEL` | `local-helper` (`model`) | Model identifier sent to the backend |
| `DELEGATE_TIMEOUT` | `300` (`timeout_seconds`) | Per-request timeout in seconds (10s connect limit) |
| `DELEGATE_MAX_CONCURRENCY` | `3` (`max_concurrency`) | Max concurrent helper requests (shared across processes via SQLite leases) |
| `DELEGATE_COOLDOWN_SECONDS` | `60` (`cooldown_seconds`) | Shared circuit-breaker cooldown after connection error or HTTP 502/503/504 |
| `DELEGATE_WORKSPACE` | *(auto-detected git root)* | Optional explicit absolute workspace root |
| `DELEGATE_ALLOWED_ROOTS` | *(all non-hidden dirs)* (`allowed_roots`) | Optional comma-separated allowlist of top-level directories |
| `DELEGATE_LOG_DB` | `<binary-dir>/delegate_log.db` (`log_db`) | SQLite log DB path (`off` disables SQLite logging) |
| `DELEGATE_DASHBOARD_HOST` | `127.0.0.1` (`dashboard.host`) | Listen host for `delegate-mcp dashboard` |
| `DELEGATE_DASHBOARD_PORT` | `8787` (`dashboard.port`) | Listen port for `delegate-mcp dashboard` |

---

## Security & Workspace Resolution

- **Workspace auto-detection:** When `DELEGATE_WORKSPACE` is unset, `delegate-mcp` walks up from its `cwd` (inherited from the calling harness) to the nearest `.git` directory, allowing one global MCP registration to work across every repo.
- **Loopback-only file reads:** Local `sources` are only allowed when `DELEGATE_CHAT_URL` points to `127.0.0.1` or `::1`.
- **Safe file access:** Uses Go's `os.OpenRoot` plus per-segment `Lstat` checks to block path traversal, symlinks, hidden files/dirs, common build directories (`node_modules`, `dist`, `target`, `vendor`, etc.), binary files, and files over 2 MiB.
- **Output validation:** Strips `<think>...</think>` blocks, rejects truncated/malformed streams, and rejects hallucinated raw `<function_calls>` / `<tool_call>` blocks.

---

## Design Decisions & Neutral Naming

- **Backend- and model-agnostic skills & tool schemas:** Tool names (`delegate_task`), descriptions, and all 6 `skills/delegate-*/SKILL.md` files deliberately avoid mentioning specific local model names or inference engines (enforced by `TestSkillInvariants` in `main_test.go`).
- **Why this matters:**
  1. **Reduces delegation hesitation in frontier models:** Primary cloud agents (Claude, GPT/Codex, Gemini) can be biased against delegating when a tool advertises a specific small/local model or runtime. Neutral, capability-focused descriptions keep the routing decision centered on offloading bulk context and repetitive drafts rather than second-guessing the backend.
  2. **Swap backends freely:** You can point `DELEGATE_CHAT_URL` and `DELEGATE_MODEL` at any OpenAI-compatible server without touching skills or agent configs.

---

## Development & Tests

```sh
CGO_ENABLED=0 go test -v ./...
```
