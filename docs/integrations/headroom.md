# Headroom integration

Headroom is an optional, provider-agnostic transport compression proxy. DWYT
owns its lifecycle through the ProcessManager and configures eligible clients,
but Headroom is never a source of truth: when it is absent, unhealthy, or
incompatible, every client keeps its original endpoints, credentials, and
workflow unchanged.

Upstream: [headroomlabs-ai/headroom](https://github.com/headroomlabs-ai/headroom)
(PyPI distribution `headroom-ai`, extras `headroom-ai[proxy]`).

## Compatibility is capability-driven

DWYT does not keep an allowlist of AI providers or models. Compatibility
follows what the **installed upstream release** actually supports:

- DWYT detects the installed version (`headroom --version`) once per daemon
  lifetime and refreshes the detection after an install or upgrade.
- Capability floors come from the upstream changelog:
  - **ChatGPT OAuth routing** (`init codex` with `requires_openai_auth`
    detection): Headroom **≥ 0.36.5**. Modern releases preserve the ChatGPT
    subscription endpoint; they never redirect it to pay-as-you-go.
  - **OpenCode transport plugin** (plugin API 2.x, third-party upstreams):
    Headroom **≥ 0.41.0**.
- An undetectable binary yields *unknown* capabilities. Configuration of an
  existing binary then stays conservative; the install flow assumes the
  release it is about to install is modern.
- Durable `init` targets are discovered from the installed CLI
  (`headroom init --help`), so new upstream targets are picked up without a
  DWYT change. Discovery failure falls back to the known-good set
  (`claude`, `codex`, `copilot --global`).

The client list below is DWYT's own harness taxonomy — which harnesses have an
integration path at all — not a restriction on providers, models, or
authentication methods behind those harnesses.

## Integration modes

| Client | Mode | Auth / endpoint handling |
|---|---|---|
| Claude Code | Durable `headroom init --port <port> claude` | Upstream-managed; original credentials preserved |
| Codex (API key) | Durable `headroom init --port <port> codex` | Upstream-managed |
| Codex (ChatGPT subscription) | Durable `init codex` on Headroom ≥ 0.36.5 | Subscription endpoint preserved; skipped only on legacy releases |
| GitHub Copilot | Durable `headroom init --global --port <port> copilot` | Upstream-managed |
| OpenCode | Native transport plugin (bundled upstream `_dist`) registered in the user config | Every provider's original auth and base URL preserved |
| Cursor | Manual base URL guidance (`http://127.0.0.1:<port>/v1`) | No durable `init` upstream |
| Kiro / Windsurf / Continue | Managed environment variables only | Original upstreams preserved via target variables |

DWYT never uses interactive `headroom wrap`/`unwrap`: `wrap` starts its own
proxy and CLI process, which would duplicate the managed service.

### OpenCode native transport

For OpenCode, DWYT registers the upstream-bundled plugin as a
`[pluginDir, {"proxyUrl": "http://127.0.0.1:<port>"}]` tuple in the user's
OpenCode config. The plugin forwards each request through the proxy while
carrying the provider's **original authentication and base URL**
(`x-headroom-base-url`), so OAuth subscriptions, API keys, and custom
endpoints (OpenRouter, DeepSeek, Ollama, gateways, …) all keep working. DWYT
never rewrites provider credentials or provider base URLs for OpenCode, and
never creates a second proxy or a duplicate request path.

Config management (`internal/integrate/opencode.go`):

- Path resolution: `OPENCODE_CONFIG` > `OPENCODE_HOME` >
  `~/.config/opencode` (an existing `opencode.jsonc` wins over `.json`).
- Idempotent merge: user plugins, providers, and settings are preserved;
  re-running with the same state leaves the file bytes and mtime untouched.
- A byte-exact backup is written to `<config>.dwyt-backup` before the first
  modification; a `<config>.dwyt-managed.json` sidecar records whether DWYT
  created the file.
- JSONC configs are accepted (comments/trailing commas normalized on write;
  the original bytes survive in the backup). Unparseable configs are refused,
  never overwritten.
- Port fallback updates an existing Headroom entry in place; it never creates
  a config the user does not have.
- Removal (Stop/uninstall) restores the backup byte-for-byte when present;
  otherwise it strips only the Headroom-owned entry and keeps user content.
  A config DWYT created and nobody edited is deleted.
- The bundled plugin directory is located from the managed venv (following
  the launcher symlink), with a `HEADROOM_OPENCODE_PLUGIN_PATH` override.

### Graceful degradation

If the bundled plugin is missing or the config cannot be safely written, DWYT
records a `headroom_opencode_transport` tool error (visible in diagnostics),
logs a warning, and keeps the original OpenCode workflow. Headroom failure is
never fatal to the daemon, the dashboard, or other services.

## Authentication and endpoint preservation

- **Managed env files** (`env.sh` / `env.ps1`): `OPENAI_BASE_URL` and
  `ANTHROPIC_BASE_URL` point at the local proxy. When the user's previous base
  URL was a custom upstream (not the proxy itself), DWYT preserves it in
  `OPENAI_TARGET_API_URL` / `ANTHROPIC_TARGET_API_URL`, which Headroom
  forwards to. An explicit user-set target variable always wins.
- **Proxy-URL detection**: a base URL is treated as "already proxied" (and
  not captured as an upstream) only when it is a loopback host on the
  effective port or the known Headroom range (8787, 8788–8791) with an empty
  or `/v1` path. Local inference servers on other ports (e.g. Ollama on
  11434) are preserved as real upstreams.
- **Unsafe values are dropped**: non-HTTP(S) schemes, embedded credentials,
  and malformed URLs never become forwarding targets.
- **Port fallback** (8787 → 8788–8791) rewrites the proxy variables and keeps
  the preserved upstream targets intact, in both env files and the OpenCode
  transport entry.
- **Codex ChatGPT login** is only excluded when the installed release
  predates native ChatGPT OAuth routing (< 0.36.5). No subscription is ever
  redirected to a pay-as-you-go endpoint by DWYT.

## Buffered CCR and streaming-only upstreams

DWYT spawns the proxy with `--no-ccr-response-handling` (and emits
`HEADROOM_NO_CCR_RESPONSE_HANDLING=1` in `env.sh` / `env.ps1`). This disables
Headroom's server-side "buffered CCR" path, which otherwise forces `stream:false`
on the upstream request whenever `headroom_retrieve` is present so it can resolve
retrievals server-side.

The OpenAI Responses API authenticated via **ChatGPT OAuth (Codex plan)** requires
`stream:true` and rejects non-streaming requests with `400 "Stream must be set to
true"`. Without the opt-out, GPT-6.x with ChatGPT login never worked through the
proxy in OpenCode. With it, retrieval is resolved client-side by the
`headroom_retrieve` tool the OpenCode plugin exposes (upstream issue #3082).

The flag is passed on the proxy command line (not only via the environment) so the
behavior survives reinstall/sync and is independent of how the daemon was started.
See [headroom-ccr-stream-fix.md](headroom-ccr-stream-fix.md) for the root cause,
the integration repro, and the audit of related failure modes.

## Version management

All managed dependencies are declared once in `internal/install/versions.go`
(`ToolRegistry`). Version resolution order:

1. **Explicit pin** — `DWYT_HEADROOM_VERSION`, `DWYT_RTK_VERSION`,
   `DWYT_CBMCP_VERSION`. Pins are validated against a strict version pattern;
   malformed pins are ignored, never passed to an installer (no argument
   injection).
2. **Upstream discovery** — PyPI JSON API for `headroom-ai` (yanked releases
   rejected); GitHub releases redirect for binaries.
3. **Known-good fallback** — the release this DWYT version was validated
   against (Headroom **0.46.0**), so installs stay reproducible offline.

Discovery runs **only in install/update flows**, never during daemon startup:
a slow or offline upstream cannot delay startup or trigger a disruptive
automatic upgrade. Rollback is a pin plus reinstall:

```bash
DWYT_HEADROOM_VERSION=0.45.0 dwyt install --tools=headroom
```

Headroom requires **Python 3.11–3.13** (3.12 preferred; upstream requires
≥ 3.11). DWYT's Python pre-flight and auto-install follow that range.

## Telemetry

Headroom metrics come from the proxy's `/stats` endpoint and describe the
**shared proxy** (scope `global`), never a per-project attribution:

- `tokens_saved` and `requests` are observed tool counters when available.
- Integration context — optimization `mode`, `primary_model`, observed
  `providers`, and input/output token counters — is surfaced only when the
  proxy reports it. The proxy's `"unknown"` model placeholder is not shown.
- Absent values stay empty and render as a dash (`—`), never as a fabricated
  zero. See [tokens saved and provenance](../metrics/tokens-saved.md).

## Security posture

- Metadata and downloads use HTTPS only, from an allowlist of official hosts
  (`pypi.org`, `github.com`, `api.github.com`, `raw.githubusercontent.com`);
  redirects are validated and metadata responses are size-bounded.
- The proxy binds loopback only; DWYT does not expose it to the network.
- Config writes are merge-based with byte-exact backups; credentials and
  user-owned fields are never rewritten.
- Version pins and discovered versions are pattern-validated before reaching
  `pip` or download URLs.

## Validation levels

Be precise about what has been verified:

| Level | Status |
|---|---|
| Unit tests (capability floors, config merge/backup/removal, env preservation, version resolution, telemetry parsing) | ✅ Passing — full Go suite green |
| Mocked HTTP (`/stats` payloads, PyPI metadata, port fallback) | ✅ Passing |
| Local inspection of installed Headroom 0.46.0 (bundled plugin, `/stats` fields, `init` targets) | ✅ Verified on Linux |
| Live authenticated end-to-end (real ChatGPT/Claude subscriptions, third-party providers through the proxy) | ⚠️ Not executed as part of this change; capability floors are sourced from the upstream changelog |

Do not present an integration as validated beyond the level actually
exercised. See [benchmarks and measurement policy](../metrics/benchmarks.md)
before turning any measurement into a product claim.
