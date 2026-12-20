# Headroom buffered-CCR `stream:false` bug — fix + audit

**Date:** 2026-12-20 · **Scope:** DWYT-managed Headroom proxy + OpenCode (OpenAI /
ChatGPT OAuth) · **Upstream:** `headroom-ai` 0.46.0

## TL;DR

A streaming `POST /v1/responses` whose tools carry `headroom_retrieve` made
Headroom's OpenAI handler force `stream:false` on the upstream request
("buffered CCR"). The OpenAI Responses API authenticated via **ChatGPT OAuth
(Codex plan)** requires `stream:true` and answers `400 "Stream must be set to
true"`. GPT-6.x with ChatGPT login therefore never worked through the proxy.

**Fix shipped (Option A, DWYT-side, durable):** DWYT now spawns the proxy with
`--no-ccr-response-handling` on the command line and emits
`HEADROOM_NO_CCR_RESPONSE_HANDLING=1` in the managed env files. Retrieval is
resolved client-side by the `headroom_retrieve` tool the OpenCode plugin already
exposes. This survives `dwyt reinstall`/`sync` and does not depend on the
daemon's inherited environment.

| Acceptance criterion | Status |
|---|---|
| No request to `api.openai.com/v1/responses` leaves the proxy with `stream:false` | ✅ Verified by integration repro (mock upstream) |
| GPT-6.x (ChatGPT login) works in OpenCode through the DWYT proxy | ✅ Workaround verified live; fix made durable (manual re-check below) |
| Fix survives `dwyt reinstall`/`sync` | ✅ Flag in spawn args + env generator (unit-tested) |
| Audit report with per-item status + evidence | ✅ Below |

---

## 1. Root cause — why `is_chatgpt_auth` was `False` (task item 2)

Two **different** detectors disagree on the same request:

- `headroom/proxy/auth_mode.py::classify_auth_mode` is **shape-based**: any
  `Authorization: Bearer <jwt>` (3 dot-separated segments) → `AuthMode.OAUTH`.
  This is why the log showed `auth_mode=oauth`.
- `headroom/providers/codex/runtime.py::resolve_codex_routing` decides
  `is_chatgpt_auth` **only** from:
  1. a `chatgpt-account-id` header, or
  2. the OAuth JWT's `https://api.openai.com/auth` → `chatgpt_account_id` claim.

The buffering gate `_should_buffer_openai_responses_stream_ccr`
(`openai.py:1466`) excludes ChatGPT auth via `not is_chatgpt_auth` — **not** via
`auth_mode`. So a request can be correctly classified `oauth` yet still be
buffered because the account-claim detection returned `False`.

**Evidence gathered:**

- The stored OpenAI OAuth access token (`~/.local/share/opencode/auth.json`)
  **does** carry `https://api.openai.com/auth.chatgpt_account_id`, and feeding it
  to `resolve_codex_routing` returns `is_chatgpt_auth=True`. That token is
  **expired** (`expires` = 2026-09-09), so OpenCode refreshes it at runtime.
- The failing requests (21:02–21:14 UTC, `opencode.log`) were `auth_mode=oauth`
  **and** routed to `https://api.openai.com/v1/responses` (the non-ChatGPT
  branch at `openai.py:6613`), which only happens when `is_chatgpt_auth=False`.
- Therefore the JWT OpenCode V2 actually forwarded was a valid OAuth JWT **whose
  payload did not yield `chatgpt_account_id`** (refreshed/differently-scoped
  token), and it carried no `chatgpt-account-id` header. The detector works for a
  "proper" token; the runtime token simply did not match its narrow claim check.
- The original Headroom stderr entries were truncated by the daemon restart
  (`procman` opens logs with `os.Create`); the client-side `400`s survive in
  `opencode.log` (7 occurrences, `AI.Error.InvalidRequest: Stream must be set to
  true`).

**Conclusion:** the streaming decision keys on a *fragile claim detection*
(`is_chatgpt_auth`) instead of the *robust* `auth_mode==oauth` signal (or the
`api.openai.com` Responses host). OpenCode V2 also targets
`api.openai.com/v1/responses` directly for ChatGPT login (not
`chatgpt.com/backend-api`), so the "ChatGPT auth → chatgpt.com" routing
assumption does not hold for this client either.

**Direct predicate probe (installed 0.46.0):**

```
Responses gate _should_buffer_openai_responses_stream_ccr:
  is_chatgpt_auth=False, api.openai.com -> True   # BUG: would force stream:false
  is_chatgpt_auth=True,  api.openai.com -> False  # intended exclusion
  ccr handler disabled (Option A)       -> False  # the fix
Chat gate _is_openai_chat_stream_ccr_eligible:
  has is_chatgpt_auth/is_oauth parameter -> False  # cannot exclude OAuth (item 4.1)
  eligible for a streaming tools turn    -> True
```

> To capture the exact forwarded token/headers on a live recurrence, set
> `HEADROOM_CODEX_WIRE_DEBUG=1` (optionally `HEADROOM_CODEX_WIRE_DEBUG_DIR`) in
> the daemon environment and restart; `capture_codex_wire_debug`
> (`openai.py:7231`) then writes redacted wire frames including
> `is_chatgpt_auth` and `auth_mode`.

---

## 2. The fix (Option A — implemented in DWYT)

Preference order was A (dwyt) > B (upstream) > C (docs). A is implemented; B is
described below as the proper upstream follow-up; C is covered by this doc and a
section in `headroom.md`.

### Changes

- `core/internal/server/tool_sources.go` — new `headroomProcessArgs()` helper
  (next to `codebaseProcessArgs()`):
  `{"proxy", "--port", "{port}", "--no-ccr-response-handling"}`. Used by both the
  initial registration and every tool-source re-registration.
- `core/internal/server/server.go` — `Register("headroom", …, headroomProcessArgs()...)`.
- `core/internal/env/env.go` — `unixEnvContent` / `windowsEnvContent` now emit
  `HEADROOM_NO_CCR_RESPONSE_HANDLING=1`; `updateHeadroomEnvContent` (port
  republish) heals the variable into env files written by older DWYT versions.
- `docs/integrations/headroom.md` — documents the opt-out and the trade-off.

### Why the flag on the command line (not just env)

`procman.StartContext` does **not** set `cmd.Env`; the proxy inherits the
daemon's environment. The earlier manual `env.sh` edit was already **wiped by a
regeneration** (the running proxy still had the variable only because the daemon
had been started from a shell that exported it). Putting the flag in the spawn
args removes that dependency entirely. The env var is kept as belt-and-suspenders
for any Headroom helper that reads it.

### Trade-off

`--no-ccr-response-handling` disables server-side buffering of streaming replies
for CCR **globally** on this proxy. Retrieval is then resolved client-side by the
`headroom_retrieve` tool. OpenCode's bundled plugin exposes that tool for real in
sessions, so this is the intended escape hatch (upstream issue **#3082**). For a
client that does *not* expose `headroom_retrieve` client-side, compressed-context
retrieval markers would not be redeemed server-side; DWYT's supported clients
(OpenCode plugin, Codex, Claude) are unaffected in practice.

### Tests (all passing)

- `TestHeadroomProcessArgsDisableBufferedCCR` — the shared args always include the flag.
- `TestHeadroomSpawnCmdlineIncludesNoCCRFlag` — spawns a real child through
  ProcessManager with the production args and asserts the flag is in the child's
  actual command line (incl. a literal `/proc/<pid>/cmdline` read on Linux) and
  that `{port}` is substituted.
- `TestEnvContentDisablesBufferedCCR`, `TestUpdateHeadroomEnvContentHealsBufferedCCROptOut`
  — env emission + sync healing (Unix and Windows).
- Existing headroom/tool-source suites re-run green after the registration change.

### Integration repro (mock upstream that rejects `stream:false`)

`scripts/headroom_ccr_stream_repro.py` starts a throwaway proxy on an ephemeral
port (never touches the live 8787 proxy) pointed at a mock that mimics OpenAI:

```
[Scenario A] NO opt-out                 client_status=400 upstream_streams=[False]
[Scenario B] --no-ccr-response-handling client_status=200 upstream_streams=[True]
=== RESULT === PASS
```

Run: `python3 scripts/headroom_ccr_stream_repro.py` (stdlib only; `HEADROOM_BIN`
override). This directly proves the acceptance criterion "no `stream:false`
reaches `api.openai.com/v1/responses`" with the flag.

### Manual verification (OpenCode)

With the rebuilt DWYT daemon running, select **OpenAI / GPT-6.x (ChatGPT login)**
in OpenCode and send a message → streaming response, no `400`. (The active
workaround already confirmed this; the source change makes it durable.)

---

## 3. Option B — proposed upstream patch (describe; apply later / PR)

Not applied to `site-packages` (it would be lost on reinstall and Option A is the
durable fix). The minimal robust upstream change is to key the buffering decision
on the **auth mode**, not the account-claim detection, and to cover the
chat-completions path too.

### B1. Responses path — exclude OAuth from buffering

`headroom/proxy/handlers/openai.py`

```python
# BEFORE (≈L1466)
def _should_buffer_openai_responses_stream_ccr(
    *, stream, ccr_response_handler_enabled, tools, is_chatgpt_auth,
    upstream_base_url=None,
) -> bool:
    return bool(
        stream and ccr_response_handler_enabled
        and not is_chatgpt_auth
        and not is_opencode_zen_base(upstream_base_url)
        and has_ccr_retrieve_tool(tools)
    )

# AFTER — add an auth-mode signal; OAuth/subscription upstreams require streaming.
def _should_buffer_openai_responses_stream_ccr(
    *, stream, ccr_response_handler_enabled, tools, is_chatgpt_auth,
    upstream_base_url=None, is_oauth=False,
) -> bool:
    return bool(
        stream and ccr_response_handler_enabled
        and not is_chatgpt_auth
        and not is_oauth                     # ChatGPT/Codex OAuth needs stream:true
        and not is_opencode_zen_base(upstream_base_url)
        and has_ccr_retrieve_tool(tools)
    )
```

Call site (≈L7285) passes the already-computed mode:

```python
buffered_stream_ccr = _should_buffer_openai_responses_stream_ccr(
    ...,
    is_oauth=auth_mode in (AuthMode.OAUTH, AuthMode.SUBSCRIPTION),
)
```

`auth_mode` is in scope (`classify_auth_mode`, ≈L6407) and correctly returned
`oauth` for the failing request, so this excludes it regardless of the
`chatgpt_account_id` claim.

### B2. Chat-completions path — same exclusion (audit item 1)

`_is_openai_chat_stream_ccr_eligible` (≈L1510) currently has **no** ChatGPT/OAuth
exclusion. Add an `is_oauth=False` parameter and `and not is_oauth` to the return;
pass the same `auth_mode` signal at the call site (≈L4641). This protects any
streaming-required gateway reached via chat-completions (e.g. Z.AI; OpenCode Zen
is already excluded via `is_opencode_zen_base`).

### B3. Unify the `HEADROOM_BUFFERED_UPSTREAM_STREAM` knob (audit item 2)

The Anthropic handler (`anthropic.py:613`) honors
`HEADROOM_BUFFERED_UPSTREAM_STREAM` (default **on**): it sends `stream:true`
upstream and *folds* the reply, falling back to `stream:false` only if the fold
fails. The OpenAI handler has **zero** references to the knob and always sends
`stream:false` when buffering. The fuller fix is to give the OpenAI Responses
path the same "stream:true + fold" behavior behind the same knob, so a buffered
CCR turn never forces `stream:false` on a streaming-only upstream. B1/B2 are the
minimal safe subset; B3 is the complete unification.

### B4. Detection hardening (optional)

`resolve_codex_routing` works for a proper ChatGPT JWT (verified). Rather than
broadening the claim heuristic (risk of misrouting PAYG), prefer B1's use of
`auth_mode` for the streaming decision. If a routing-level fix is still wanted,
treat an OpenAI OAuth JWT aimed at `api.openai.com/v1/responses` as
streaming-required even without the account claim.

### Suggested upstream unit tests

- `_should_buffer_openai_responses_stream_ccr(..., is_oauth=True) is False`
  (and for `api.openai.com` + oauth).
- `_is_openai_chat_stream_ccr_eligible(..., is_oauth=True) is False`.
- The mock-upstream repro in `scripts/headroom_ccr_stream_repro.py` as an
  integration case.

---

## 4. Audit — same family and surroundings (task item 3)

Status legend: **Confirmed** (evidence below) · **Needs upstream patch** ·
**Not applicable** · **Proposal**.

### 4.1 Buffered flip on the chat-completions path — **Confirmed / needs upstream patch (B2)**

`openai.py:5668` `buffered_chat_ccr` → `openai.py:5677` `body["stream"] = False`.
Eligibility `_is_openai_chat_stream_ccr_eligible` (≈L1510) excludes OpenCode Zen
(`is_opencode_zen_base`) but **not** ChatGPT/OAuth. A streaming-required gateway
reached via chat-completions (e.g. Z.AI) could be flipped to `stream:false`.
Option A removes the risk on the DWYT proxy entirely (handler disabled); B2 fixes
it upstream for everyone.

### 4.2 Knob inconsistency `HEADROOM_BUFFERED_UPSTREAM_STREAM` — **Confirmed / needs upstream patch (B3)**

Only the Anthropic handler consults it (`anthropic.py:616`, default on =
`stream:true` + fold). `grep -c HEADROOM_BUFFERED_UPSTREAM_STREAM openai.py` → **0**.
Behavior is inconsistent across handlers; unify per B3.

### 4.3 Venv drift / orphaned venvs — **Confirmed / proposal**

- `install.Headroom` (`core/internal/install/headroom.go:33`) creates a fresh
  `headroom-venv-<random>` via `os.MkdirTemp` on **every** install and only
  republishes the `~/.dwyt/bin/headroom` symlink. It never removes old venvs.
- Observed: **6 venvs × ~901 MB ≈ 5.4 GB**; the launcher points at
  `headroom-venv-822122006` (the live one), the other 5 are orphans.
- The OpenCode plugin path written into `opencode.json` is a hash-specific
  absolute path (`…/headroom-venv-822122006/…/opencode/_dist`). It is resolved by
  `headroom.OpenCodePluginDir` (launcher symlink → venv, else newest venv) and is
  currently consistent, but if that venv is removed the plugin breaks silently
  until re-configured. (The task's earlier state referenced `…3866090011`; it has
  since been re-pointed to the live venv.)
- **Proposal:** introduce a stable `~/.dwyt/headroom-current` symlink managed by
  DWYT, point the launcher *and* the OpenCode plugin at it, and prune orphaned
  `headroom-venv-*` dirs on reinstall (keep the current + the one in use). A
  `HEADROOM_OPENCODE_PLUGIN_PATH` override already exists as a manual escape.

### 4.4 Proxy observability of upstream 4xx — **Confirmed / proposal**

- The `400 "Stream must be set to true"` produced **no `ERROR` line** in
  `headroom-stderr.log`; diagnosis required cross-referencing
  `mutation_reasons=…ccr_streaming_retrieve_buffered_non_stream` with
  `event=proxy_inbound_response … status=400` (both INFO).
- Live `/stats` `recent_requests` records `request_id`, model, provider, tokens,
  transforms, latency — but **not** the upstream HTTP status nor mutation reasons.
- **Proposal:** log upstream 4xx/5xx bodies (or a bounded preview) at `WARNING`
  with the `request_id`, and add `upstream_status` + `mutation_reasons` to
  `recent_requests`/`request_logs` and per-mutation counters to `/stats`.

### 4.5 Daemon resilience / supervision — **Confirmed / proposal**

- No systemd user unit exists in the repo; the daemon was started from a terminal
  (vte scope). `dwyt stop` → `procutil.StopAllTracked…`
  (`core/cmd/dwyt/cli/root/root.go:341,383`) terminates proxy + codebase +
  obsidian MCP; nothing resurrects them afterwards.
- Within a live daemon, `newServiceReconciler`
  (`core/internal/server/managed_services.go`) restarts managed services, but the
  daemon itself is unsupervised: closing the terminal kills everything, and
  OpenCode sessions pointed at `127.0.0.1:8787` lose the proxy.
- **Proposal:** ship a systemd `--user` unit (or equivalent launchd/Windows
  service) with `Restart=on-failure`, or a supervised respawn. Note the effect on
  open OpenCode sessions: a proxy restart briefly interrupts in-flight requests;
  the plugin reconnects to the same loopback port.

### 4.6 Related upstream issues referenced in code — **Reviewed**

| Issue | Where | Relevance to DWYT paths (OpenCode + Z.AI + OpenAI OAuth) |
|---|---|---|
| #3082 | `cli/proxy.py:601` | The `--no-ccr-response-handling` escape hatch — **this fix** |
| #3656 | `openai.py:1478,1532` | Zen `403 FreeTierError` on reshaped requests — already excluded via `is_opencode_zen_base` |
| #3810 | `openai.py:1525` | No-tools requests must not be handed a tools array — enforced in chat eligibility |
| #2836 | `openai.py:1552,4680` | CCR marker ownership/injection — guarded |
| #1877 | `openai.py:7276` | Mid-SSE splicing out of scope → the buffered flip exists because of this |
| #820 | `openai.py:1352,7250` | Responses→messages waste parsing — unrelated to streaming |
| #3071 / #3078 | `openai.py:5666,5678` | TTFB / strict-gateway `Accept` handling on the buffered chat path |

The uncorrected variant for DWYT's paths is the **OAuth streaming flip** itself
(#3082 family): OpenCode Zen is guarded, but OpenAI ChatGPT OAuth was not (root
cause §1) and chat-completions OAuth/Z.AI is not (4.1). Option A closes it locally;
B1/B2 close it upstream.

### 4.7 Provider quota / rate-limit visibility — **Proposal (partially present)**

- The `Alibaba Token Plan "Allocated quota exceeded"` and ChatGPT
  `"Usage limit reached for 5 hour"` errors are **provider-side**, not DWYT bugs.
- Headroom already tracks subscription quota internally
  (`get_quota_registry`, `get_codex_rate_limit_state`, `get_copilot_quota_tracker`,
  `server.py:2593–2619`) and `/stats` exposes `rate_limiter`,
  `subscription_window`, `cost`, `recent_requests`.
- However live `/stats` shows `subscription_window.latest = null` (no active
  window data captured) and `recent_requests` has no upstream status, so a
  quota/ratelimit 429 is not quickly diagnosable per provider.
- **Proposal:** surface per-provider quota/ratelimit state (Codex 5-hour window,
  Copilot quota, upstream 429 `Retry-After`) in `/stats` and in `dwyt doctor` /
  `dwyt status`, so "quota exceeded" is distinguishable from a proxy mutation bug.

---

## 5. Files changed / added

- `core/internal/server/tool_sources.go` (helper + re-registration)
- `core/internal/server/server.go` (initial registration)
- `core/internal/env/env.go` (env emission + healing)
- `core/internal/server/tool_sources_test.go`, `core/internal/env/env_test.go` (updated/added tests)
- `core/internal/server/headroom_spawn_test.go` (new spawn/cmdline tests)
- `scripts/headroom_ccr_stream_repro.py` (new integration repro)
- `docs/integrations/headroom.md` (opt-out section)
- `docs/integrations/headroom-ccr-stream-fix.md` (this report)