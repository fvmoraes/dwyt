# DWYT multi-project concurrency & context isolation — diagnosis & phased plan

**Principle:** *shared control plane, isolated operational contexts per project and
session. The UI is a consumer of those contexts, never the authority that sets the
MCPs' execution context.*

**Date:** 2026-12-20 · **Status:** root cause confirmed (with a live reproduction);
phased plan. No wide refactor started yet — per the task, root cause first.

---

## 1. Live reproduction (observed, not hypothetical)

An agent session working in **`dwyt`** called `dwyt_obsidian.obsidian_save_context`.
The session note was written to:

```
~/.dwyt/projects/da36249bd74b_kubepeep/90-sessions/compact/session-20261220-184017-1abf6d24.md
```

i.e. the **KubePeep** vault, while `state.json.current_project` was `dwyt`. The
write was routed to whatever project the **UI had selected**, not the requesting
session's project. This is exactly the cross-project contamination the task
describes, and it happens on every obsidian read/write, telemetry credit, and
context snapshot.

---

## 2. Root cause (code evidence)

A **single shared mutable active project + a single active vault**, mutated by UI
selection, is used as the operational context for *all* MCP requests:

1. **UI selection mutates shared state** — `server/handlers_project.go:33-55`
   (`switchProject`):
   ```go
   ds.DefaultProject = body.Path
   ds.StartCwd = body.Path
   ...
   ds.loadProjectObsidian(body.Path)   // swaps the ONE vault pointer
   ```
2. **One active vault pointer** — `server/handlers_project.go:104-115`
   (`projectObsidian()` / `setProjectObsidian`): a single `ds.ProjectObsidian`
   swapped under a write lock. `server.go:158` notes every vault handler reads it.
3. **MCP handlers resolve the project from that shared field**, not from the
   request/session:
   - `handlers_obsidian.go:382,433` → `project := ds.DefaultProject`
   - `handlers_mcp.go:78` → `body.ProjectPath = ds.DefaultProject`
   - `handlers_telemetry.go:59` → `project := ds.DefaultProject`
   - `handlers_context.go:14` → `cwd := ds.DefaultProject`
   - `handlers_status.go:49,896` → `ds.DefaultProject`
4. **MCP clients propagate no project identity.** `.mcp.json` launches
   `dwyt obsidian-mcp` / `optimizer-mcp` / `mcp-proxy` with only `DWYT_API_URL`;
   no project/session id is sent per request (`cmd/dwyt/cli/root/mcpproxy.go`
   resolves only the API URL). The daemon therefore falls back to its active
   project.

**Consequence:** selecting a project in the UI redirects *every* session's MCP
operations (any harness, any project, including background sessions) to the
selected project's vault/index/telemetry. `state.json` is written separately and
can lag, so it is not a reliable authority either.

### What is already per-project (do not regress)
- Project dirs are keyed by a canonical hash: `~/.dwyt/projects/<hash>_<name>`
  (`db.HashPath(realPath)`); 15 project dirs exist.
- Codebase indexes are per-project (CBM cache + project name); `index_repository`,
  `query_graph`, `search_graph` all take an explicit `project`/`repo_path`.
- The store has per-project rows (`GetActiveProject(hash)`, `TouchProject`).

So the **identity primitive exists**; what is missing is **propagation + a
multi-context registry + decoupling the UI from operational context**.

---

## 3. Target architecture

- **Canonical identity:** `project_id = db.HashPath(realRepoPath)` + the real path.
  Resolve once per harness session (from the session's cwd / an explicit id),
  validate it exists, and bind the session to it.
- **Per-request propagation:** every MCP call carries `project_id` (and
  `session_id`, `request_id`). The MCP client reads its launch cwd (the harness
  starts it in the project dir) or an explicit `DWYT_PROJECT_ID`, resolves the
  canonical id, and sends it per request (header/param). The daemon **never**
  infers the operational project from `DefaultProject`.
- **Project-context registry:** `map[projectID]*ProjectContext{vault, index,
  telemetry, mu}` on the daemon, constructed/attached lazily and cached. Replaces
  the single `ProjectObsidian` pointer for operational paths. Independent projects
  use independent locks (no global serialization).
- **UI = consumer:** `switchProject` sets a *viewing* project for dashboard
  rendering only. It must not swap operational contexts or cancel another
  project's indexing. Background sessions keep their bound contexts.
- **Validation + fail-open guardrail:** if the requested context is missing,
  invalid, or ambiguous, reject **only that operation** with an explicit error —
  **never** fall back to another project/vault. The agent continues with native
  tools (ties into `docs/architecture/fail-open.md`).
- **Isolation:** obsidian reads/writes/searches hit only the requesting project's
  vault; codebase indexes/graphs/caches stay per-project; optimizer
  telemetry/tasks/savings are keyed by `project_id + session_id` (no global
  fallback for specific metrics).
- **Observability:** correlate `project_id`/`session_id`/`request_id`; log routing
  errors and context inconsistencies; UI shows the selected project's data without
  interfering with background operations.

---

## 4. Phased plan

- **Phase A — Diagnosis (this pass):** live repro + root cause (§1–2). ✅
- **Phase B — Identity & propagation (foundation):**
  - MCP client resolves canonical project id from launch cwd / `DWYT_PROJECT_ID`;
    send `project_id`/`session_id` per request.
  - Daemon resolves the operational project from the request, validates it, and
    rejects ambiguous/missing context (no cross-project fallback).
  - Keep `DefaultProject` only as a UI/viewing default.
- **Phase C — Multi-context registry:** replace the single vault pointer with a
  per-project context registry on operational paths (obsidian first, then
  telemetry/context). Per-project locking; concurrent vault writes safe.
- **Phase D — Optimizer & codebase isolation:** key telemetry/tasks/savings by
  project+session; verify codebase concurrent index/query across repos.
- **Phase E — UI decoupling & observability:** viewing-only selection; correlation
  ids; routing-error surfacing.
- **Phase F — Validation (§5) + docs.** Race detector mandatory.

Each phase is independently testable and reversible; no big-bang refactor.

---

## 5. Validation matrix (task item 7) — Phase F

| Scenario | Method |
|---|---|
| Codex on dwyt + OpenCode on KubePeep + another harness on Reforge, simultaneously | 3 sessions, distinct vaults; assert zero cross-writes |
| Multiple instances of same harness on different projects | per-session binding |
| Multiple sessions on the same project | session_id distinction; consistent concurrent writes |
| Constant UI project switching during background work | background contexts unchanged |
| Concurrent writes to distinct vaults | race detector + isolation asserts |
| Concurrent index + query on different repos | codebase isolation |
| MCP/daemon restart with existing sessions | rebind by canonical id |
| Invalid / missing project id | explicit per-op error; no fallback; harness continues |
| Windows / Linux / macOS | path hashing + cwd resolution parity |

Acceptance: zero cross-project contamination of memory/index/telemetry; zero
operational dependence on the UI-selected project; existing vaults/ids/data
preserved; no functional/visual/performance regression.

---

## 6. Relationship to the other efforts

- **Fail-open** (`fail-open.md`): the guardrail "reject only the affected op, never
  use another project as fallback, let the agent continue natively" is shared.
- **Streaming fix** (`../integrations/headroom-ccr-stream-fix.md`): independent,
  already shipped on `fix/headroom-ccr-stream-flip`.

---

## 7. Implemented this pass (Phase B + C core, obsidian/memory path)

Backward-compatible: requests **without** an explicit project keep the legacy
viewing-project behavior, so the UI and older clients are unchanged.

- **MCP client binding + propagation** (`internal/mcp/project.go`): the MCP instance
  binds its project at startup (`DWYT_PROJECT_PATH` override, else the launch cwd)
  and injects `X-Dwyt-Project` on every daemon request via a `RoundTripper`.
  Wired into `NewObsidianTools` and `NewOptimizerTools`.
- **Daemon resolution + guardrail** (`internal/server/project_context.go`):
  `requestProjectPath` (header > `project` query > viewing default),
  `requestObsidian` (validates an explicit project — exists, is a dir, registered —
  and rejects invalid/unregistered for that operation only, never substituting
  another vault), and `obsidianForProject` (per-project vault registry; the viewing
  project reuses the loaded `ProjectObsidian`).
- **Handlers wired to the request-bound vault/context:** `/obsidian/*`
  (status, search, save, save-context, summarize, open, open-dir), canonical
  list/upsert + memory compile, and memory briefing/handoff/lint.
- **Telemetry attribution (Phase D, done):** `optimizer.Usage` carries `ProjectID`;
  `apiOptimizerUsage` sets it from the request, `RecordUsage` and task-completion use
  it (falling back to the viewing project only when unbound). Codebase/MCP usage:
  the `mcp-proxy` reporter sends the bound project header and `apiMCPUsage` →
  `recordMCPCallForProject` credits that project's ledger.
- **Cross-project housekeeping guard:** a request-bound save on a non-viewing
  project does not trigger the viewing vault's session-close retention pass.
- **Tests (all green, incl. `-race`):** resolution precedence; invalid/unregistered
  rejection with no fallback; a B-bound write does not contaminate the viewing
  project A (and vice versa); concurrent writes to distinct vaults stay isolated;
  usage attributed to the request project, not the viewing one; MCP header
  injection / unbound / explicit-wins.
- Startup-tax baseline raised deliberately for the fail-open instruction clause
  (2805 B/702 tok → 3174 B/794 tok).

### Remaining phases (not yet implemented)
- **Per-project retention** for non-viewing vaults (the housekeeper is bound to the
  viewing vault; non-viewing vaults are isolated but not yet auto-pruned).
- **Optimizer session/loop state keying** is by `task_id` only; distinct projects
  reusing the same `task_id` (e.g. the `"default"` fallback) would share budget/stop
  state. Key by project+task to fully isolate.
- **`session_id` propagation + observability correlation (Phase E)** and full
  UI/viewing decoupling audit.
- **Codebase concurrent index/query** is isolated inside the CBM binary (explicit
  `project`/`repo_path`); DWYT's shim + usage attribution are now project-bound.
  Verify concurrent cross-repo index/query end-to-end (Phase F).
- **Validation matrix (§5)** end-to-end across harnesses/OS (Phase F).