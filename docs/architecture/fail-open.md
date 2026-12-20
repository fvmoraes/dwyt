# DWYT fail-open architecture — diagnosis & phased plan

**Principle:** *"DWYT enhances your workflow, but never becomes a requirement for
it."* DWYT is a complementary optimization layer. Its unavailability, shutdown,
failure, or uninstall must never prevent the user's AI harnesses from working
natively.

**Date:** 2026-12-20 · **Status:** diagnosis + plan; Phase 1 partially implemented.
This document is deliberately honest about what is and is not verified — per the
task, **no transparent-fallback claim is made without technical evidence**.

---

## 1. What is already fail-open (do not regress)

Evidence-based inventory of existing graceful-degradation behavior:

| Area | Behavior | Evidence |
|---|---|---|
| Headroom absent/unhealthy at configure time | Original workflow preserved; a `headroom_opencode_transport` tool error is recorded, never fatal | `headroom_integration.go:255-278`; `docs/integrations/headroom.md` "Graceful degradation" |
| OpenCode config merge | Idempotent; byte-exact `.dwyt-backup`; refuses unparseable configs; preserves user plugins/providers; reversible removal restores backup | `integrate/opencode.go:104-179,266-287` |
| Provider auth/endpoints | Never rewritten for OpenCode; original base URL carried via `x-headroom-base-url`; custom upstreams preserved in `*_TARGET_API_URL` | `integrate/opencode.go:14-26`; `env/upstream.go`; `headroom.md` |
| Capability-driven compatibility | No provider allowlist; floors from installed release; unknown → conservative | `headroom.md` "Compatibility is capability-driven" |
| Daemon boot | Headroom/MCP/vault failures are non-fatal; dashboard-first startup | `server/server.go`, `server/startup.go` |
| MCP config | Merge-based, preserves user servers and the codebase proxy | `mcpregistry/registry.go` |
| Tool-source transitions | Two-service handoff with rollback to the previous source on failure | `server/tool_sources.go:143-263` |

These satisfy much of task item 4 (idempotent, reversible, recoverable, no user
config overwrite) **at configure time**. The gaps below are about **runtime
unavailability**, which is a different failure mode.

---

## 2. Confirmed gaps (runtime fail-open)

### G1 — Agent contract mandates MCP-first with no fallback clause · **FIXED (Phase 1)**

`integrate/instructions.go::dwytInstructions()` said *"Mandatory flow: Optimizer →
Codebase → Obsidian"* and *"Do not begin with grep/rg/find…"* with **no** guidance
for when a DWYT MCP is unavailable. An agent obeying it would call dead MCPs
instead of native tools. The MCPs are stdio clients over the daemon API
(`.mcp.json` → `DWYT_API_URL=http://localhost:2737/api`), so **daemon-down couples
to MCP failure**.

**Fix shipped:** appended a stable *"Fail-open: DWYT is optional"* section
(fall back to native tools; never block/retry indefinitely). Appended at the end
to keep the existing prefix bytes cache-stable; size budget (3500 B) still met;
`TestEntryContractIsFailOpen` added.

### G2 — OpenCode plugin has NO proxy-down fallback · **CONFIRMED, needs decision/upstream**

The bundled plugin (`headroom/providers/opencode/_dist/index.js`) monkey-patches
`globalThis.fetch`, `http(s).request`, `http2.connect`, and
`childProcess.spawn/exec/fork`. The fetch wrapper:

```js
globalThis.fetch = async (...args) => {
  const current = getState();
  if (!current) return state.originalFetch(...args);      // transport off -> direct
  const proxy = usableProxyUrl(current.proxyUrl);
  if (!proxy) return state.originalFetch(...args);         // no proxy URL -> direct
  const [nextInput, nextInit] = withRoutedFetchInput(...); // rewrite to proxy
  return state.originalFetch(nextInput, nextInit);         // NO try/catch fallback
};
```

Fallback exists only when the transport is **uninstalled** or `proxyUrl` is empty
— **not** when the proxy process is merely down. With the plugin installed and the
proxy dead, every AI call fails (connection refused). No `ECONNREFUSED`/health
handling exists in the plugin. This is the core of task items 2/4/6
("Headroom indisponível durante uma sessão ativa").

**Options (decision needed):**
- **U1 (upstream plugin, preferred):** on a *connection-establishment* error only
  (ECONNREFUSED / DNS / socket hang-up before any response byte), retry once via
  `originalFetch` with the **original unrouted** input. Must NOT retry mid-stream
  or after a response started (avoids double billing / side-effect re-execution —
  task item 2). This is an upstream `headroom-ai` change (local patch + PR), like
  the streaming fix's Option B.
- **D1 (DWYT-side):** a watcher that disables the transport entry when the proxy
  is unhealthy. Racy with open sessions; OpenCode loads plugins at startup, so a
  mid-session config change may not take effect. Weaker; not recommended alone.
- **Native:** OpenCode has no documented fallback-base-URL mechanism; must be
  verified before relying on it. **Do not claim transparent fallback until U1 (or
  equivalent) is implemented and tested.**

### G3 — Env-var harnesses hard-point at the proxy · **CONFIRMED, needs investigation/decision**

`env.sh`/`env.ps1` set `OPENAI_BASE_URL`/`ANTHROPIC_BASE_URL` at the proxy, and
`headroom init <client>` wires Claude/Codex/Copilot. When the proxy is down these
harnesses get connection refused with **no fallback**. Most harnesses have no
native fallback-base-URL. Achieving fail-open here without a mandatory daemon
(task item 2) is the hardest open question:
- Investigate per-harness native fallback/retry semantics first (task item 2/4).
- Candidate: only publish proxy base URLs while healthy and revert on shutdown —
  but this is racy for already-launched processes and needs a supervisor.
- **No mandatory second daemon** may be introduced (task item 2).

### G4 — Daemon is unsupervised · **CONFIRMED, proposal**

No systemd user unit / launchd / Windows service exists; the daemon runs from a
terminal. `dwyt stop` → `procutil.StopAllTracked…` kills proxy + codebase +
obsidian MCP; nothing resurrects them. Within a live daemon the
`ServiceReconciler` restarts managed services, but the daemon itself is a SPOF:
closing the terminal takes everything down, and open OpenCode sessions then hit
G2. **Proposal:** optional `systemd --user` unit (`Restart=on-failure`) or
supervised respawn; document the effect on open sessions. (Overlaps streaming-fix
audit item 5.)

### G5 — Venv drift / orphaned venvs · **CONFIRMED, proposal**

`install/headroom.go:33` creates a fresh `headroom-venv-<random>` per install and
never prunes old ones (6 venvs ≈ 5.4 GB, 5 orphans). The OpenCode plugin path is a
hash-specific absolute path; if that venv is removed the plugin breaks silently.
**Proposal:** stable `~/.dwyt/headroom-current` symlink for launcher + plugin;
prune orphans on reinstall. (Streaming-fix audit item 3.)

### G6 — Observability of degraded/fallback state · **CONFIRMED, proposal**

Proxy upstream 4xx produces no `ERROR` log and `/stats recent_requests` carries no
upstream status/mutation reasons; `subscription_window.latest=null`. The UI does
not clearly distinguish "DWYT down / in fallback" from provider auth/quota/rate
errors. **Proposal:** surface component availability + fallback state in the
dashboard and `dwyt doctor`/`status`; log upstream 4xx with request_id; expose
per-provider quota/ratelimit. Never log credentials/tokens (task item 5).
(Streaming-fix audit items 4/7.)

### G7 — MCP timeouts · **REVIEW, minor**

Codex MCP config uses `startup_timeout_sec=20`, `tool_timeout_sec=120`
(`mcpregistry/registry.go:762`). 120 s per tool call is long; combined with G1's
fix the agent won't block, but consider a shorter fail-fast tool timeout so a dead
MCP degrades quickly (task item 3: avoid excessive timeouts).

---

## 3. Harness-by-harness audit (task item 4)

| Harness | Wiring | Configure-time fail-open | Runtime proxy-down | Notes |
|---|---|---|---|---|
| OpenCode | Native transport plugin | ✅ robust merge/backup/revert | ❌ G2 (no fallback) | plugin patches fetch/http/childProcess |
| Claude Code | `headroom init claude` + `ANTHROPIC_BASE_URL` | ✅ degradation | ❌ G3 | verify native retry/fallback |
| Codex (API key / ChatGPT OAuth) | `headroom init codex` (OAuth ≥0.36.5) + `OPENAI_BASE_URL` | ✅ capability floor | ❌ G3 | streaming fix applied; OAuth needs stream:true |
| GitHub Copilot | `headroom init --global copilot` | ✅ | ❌ G3 | strict gateway (#3078) |
| Cursor | Manual base URL guidance | ✅ (no auto config) | ❌ G3 | user-owned base URL |
| Kiro / Windsurf / Continue | Managed env vars only | ✅ | ❌ G3 | original upstreams preserved |

Project-scoped config is already preferred (instruction files, `.mcp.json`,
OpenCode config merge). Guardrails: never overwrite user credentials/models;
idempotent + reversible writes (already present for OpenCode; extend parity to
others as needed).

---

## 4. Phased plan

- **Phase 1 — Diagnosis + safe fixes (this pass):** inventory (§1), gaps (§2),
  agent fail-open contract (G1) **implemented + tested**.
- **Phase 2 — Runtime fail-open design (decision needed):** choose U1 vs D1 for
  OpenCode (G2); investigate native fallback for env-var harnesses (G3); decide
  daemon supervision mechanism (G4). These carry regression risk and/or upstream
  patches → confirm approach before implementing.
- **Phase 3 — Implement chosen mechanisms** with safe-retry semantics (no
  double-billing / side-effect re-execution), per-harness guardrails, and
  idempotent/reversible config.
- **Phase 4 — Resilience & observability:** venv stability (G5), degraded/fallback
  UI + doctor/status (G6), fail-fast MCP timeouts (G7), fault isolation.
- **Phase 5 — Validation matrix (§5) + docs.** No transparent-fallback claim
  without a passing test.

---

## 5. Validation matrix (task item 6) — to execute in Phase 5

| Scenario | Method | Status |
|---|---|---|
| DWYT fully operational | existing Go suites + live proxy | ✅ suites green |
| Daemon stopped normally / abruptly | stop daemon mid-session; observe harness | ⏳ needs G2/G3 fix first |
| Headroom unavailable during active session | kill proxy; assert direct fallback | ⏳ currently FAILS (G2) |
| MCPs unavailable individually / together | stop each MCP; assert native fallback | ⏳ G1 mitigates agent side |
| Ports unavailable / startup failure | occupy 8787/9749/2737; assert fallback port + degradation | partial (port fallback exists) |
| Providers: API key / OAuth / subscription | per-provider through proxy | streaming OAuth repro ✅ |
| OS reboot | daemon supervision (G4) | ⏳ |
| install / update / sync / reinstall / uninstall | config reversibility + venv stability | partial (OpenCode revert ✅; G5) |
| Windows / Linux / macOS | cross-OS env + service paths | ⏳ |

---

## 6. Implemented this pass

- `integrate/instructions.go` — fail-open section appended to the agent contract.
- `integrate/instructions_test.go` — `TestEntryContractIsFailOpen`; size budget held.
- (Streaming fix, branch `fix/headroom-ccr-stream-flip`, addresses item 2's
  "corrija definitivamente o problema de streaming" — see
  `docs/integrations/headroom-ccr-stream-fix.md`.)

**Not yet implemented (need decisions / upstream / larger effort):** G2–G7.