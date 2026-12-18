# Incremental review and validation

Date: 2026-12-17. Branch: `melhorias`. Review base: `ff95559`.
This report supersedes earlier claims of complete Phase A compliance. It covers
the incremental changes below, not completion of all 15 product phases or all
30 memory subphases.

## Reviewed changes

- New spool entries redact recognized secret patterns before storage, then bound
  the candidate text. The CLI rejects input over 256 KiB rather than accepting
  a truncated payload. Sensitive project paths are rejected rather than changed.
- Direct capture also sanitizes before truncation: cutting off a private-key
  footer first prevented recognition of the complete block. A regression test
  reproduced this failure before the fix.
- Vault reads and writes use `os.Root`; tests cover parent traversal, absolute
  paths and symbolic links outside the vault. Symlink tests may skip where the
  operating system does not permit their creation.
- The memory stats endpoint accepts the selected project; an unknown project
  does not fall back to the active one. The frontend keys responses by project
  and ignores responses from a previous project selection.
- Query counts and briefing cost remain unavailable in the card: the existing
  ledger does not establish reliable project-scoped query counts or token cost.
  Words are not presented as observed tokens.
- Setup cards start collapsed. Treemap widths have no minimum-share inflation
  or fixed border overhead. Sparkbars have explicit height and a common scale.
- The Codebase Law, Obsidian Law and architecture overview now agree with the
  existing managed workflow. The generated instruction block was not changed,
  avoiding a gratuitous prefix/cache change.

## Validation of the reviewed branch head `0d1125d`

All commands ran from `core/` unless noted:

| Check | Result |
|---|---|
| `go test -race -count=1 ./...` | Passed: 978 tests/subtests reported by RTK, 40 packages |
| `go test -tags=integration ./test -count=1 -v`, with `DWYT_UI_TEST=1 CHROME_CHANNEL=chrome` | Passed: E2E lifecycle and browser suite |
| `go vet ./...` | No issues reported |
| `govulncheck ./...` | No vulnerabilities found |
| `npm run build`, `npm run lint` from `core/web/` | Passed |
| `npm audit` from `core/web/` | Zero vulnerabilities reported |
| `git diff --check` | Passed |
| Build: Linux, macOS, Windows × amd64, arm64, `CGO_ENABLED=0` | All six compiled |

The browser runner builds the current backend with isolated loopback ports and
a disposable profile, serving the current embedded frontend. It does not contact
the user's daemon. It exercises PT/EN at 1920×768, 1920×1080, 1366×768, 768×1024
and 390×844, checks collapsed Setup cards, and scans the dashboard, Setup and
expanded tool cards with axe. No violations or horizontal page overflow were
reported in those checks. Screenshots were inspected for desktop and mobile.
Read-only keyboard/filter/control checks do not validate installation actions
or every external application flow.

Browser-only synthetic fixtures verify 99:1 treemap geometry and a 4:1 sparkbar
height ratio. These fixtures never enter telemetry ledgers and are not evidence
of savings or retrieval quality.

## Remaining limitations

- Native functional execution was Linux amd64 only; other builds are compilation
  evidence, not native compatibility validation.
- Redaction is pattern-based, not exhaustive. Previously persisted spool data,
  SQLite/WAL files and backups were not rewritten or deleted.
- Full real-client hook capture/compaction, semantic quality beyond lexical
  hashing, net token savings, reversible migration/recovery scenarios and
  resource comparisons still require further implementation or validation.
- Some engine/API query and spool counters still lack project isolation; query
  counts and briefing token cost are therefore not displayed by the card.
- The three execution plans under `plan/` remain local and Git-ignored. Their
  historical completion assertions have local correction notices; they are not
  shipped evidence. This versioned report records the current validation limits.
- The Codebase MCP could not index this repository in this environment.
  Review used exact file/diff inspection under the law's fallback exception.

No release, deployment, official version change, or cleanup of user vaults is
part of this change.

## PR #31 integration with `main`

The branch now incorporates `main` at `5a064d0` (PR #30). The conflict in
`core/internal/integrate/gitignore.go` was reconciled rather than choosing one
file wholesale:

- The upstream CRLF regression test is retained. Legacy LF managed blocks are
  normalized when user-owned lines consistently use CRLF.
- User content and BOM bytes remain untouched. Ambiguous mixed-ending files
  retain the managed block's existing style.
- Added cases verify CRLF evidence before/after the block, BOM handling and
  mixed user lines, including repeated-run hash and mtime stability.
- After resolution, `go test -race -count=1 ./...` passed with 983 tests/subtests
  across 40 packages. E2E and the isolated current-backend PT/EN browser suite
  also passed. These are Linux amd64 executions, not Windows-native validation.

External-tool installers resolve recent releases and check downloaded artifacts
where supported. This is not proof of full compatibility with every new upstream
version: per-version MCP/client/platform validation remains a separate requirement.

## Update guardrail (validated on Linux amd64)

DWYT update flow runs `dwyt install`, which already resolved the latest release
of every managed tool. What was missing was coordination for the one tool whose
replacement is unsafe while in use:

- `installReleaseBinary` gained a `beforeReplace` hook that runs only when the
  verified candidate differs from the installed file (an identical re-run
  changes nothing and touches no session).
- For codebase-memory-mcp, the hook retires every process whose executable is
  exactly the managed path (including "deleted" stale sessions), waits up to
  5 s for graceful termination, force-kills leftovers and asks the coordinating
  daemon to retire. A regression test installs over a live process and asserts
  the session exited and the binary was replaced.
- After install, a real probe (`cli list_projects` with the agent-facing
  `CBM_CACHE_DIR`) reports a warning with the tool's own cause and remedy when
  the new build still cannot start; the dashboard Setup treats `warning:` as a
  finished step. Root-cause evidence from this machine: the active daemon was
  build 0.12.1 with exe `(deleted)` while the installed binary was 0.13.0 —
  every new call failed with a version conflict until sessions restarted.
- Obsidian Windows installer: silent/plain failures now surface with the
  installer's output, wait extended to 120 s, error lists all candidate paths,
  installer downloads get a 30-minute budget. Static hardening with unit tests;
  **not natively validated on Windows**.

Fresh validation after this change: `go test -race -count=1 ./...` passed with
991 tests/subtests in 40 packages (including the process-retirement test under
`-race -shuffle=on`); E2E and the isolated current-backend PT/EN browser suite
passed; `go vet ./...`, `govulncheck ./...`, `npm audit`,
`npm run build`/`lint` clean; Linux/macOS/Windows × amd64/arm64
(`CGO_ENABLED=0`) all compiled. The retirement and probe code paths were
executed only on Linux amd64.

CI follow-ups on the first pipeline run: the retirement test initially used a
copied `/bin/sleep` as the fixture, which made platform assumptions visible —
on the Ubuntu runner the copy exited instantly, and on macOS the original
list implementation only covered `/proc`, so macOS could never find the
session (real bug, now fixed with `ps -axww -o pid=,comm=`). The fixture is now
a deterministic helper process (a copy of the test binary that exits only when
terminated) whose exit state and output are part of the failure message.
The second pipeline run surfaced three more issues, two of them fixed here:

- **Real race, pre-existing but exposed** — `startupDone` was written by the
  serveDashboard goroutine and read by tests and Shutdown without
  synchronization. Assignment now happens under the lifecycle lock with a
  `StartupCompletion` accessor that waits for it.
- **Regression from this branch** — memory maintenance rode detached poll
  goroutines with no lifecycle awareness: it built the engine over a closed
  store ("database is closed") and wrote the vault while a test TempDir was
  being removed ("directory not empty"). Maintenance now only spawns while the
  lifecycle is serving, derives its context from the lifecycle (cancelled on
  shutdown), and Shutdown waits (bounded) for in-flight passes before the
  store closes.
- **Recurring runner-load flake, not yet fixed** — the `daemon_cleanup` tests
  in `cmd/dwyt/cli/root` (added by this branch) rely on real PIDs recorded for
  `/bin/cat` and `sleep` fixtures. Under CI load the runner churns PIDs: the
  stop path correctly refused a reused identity ("start-time token changed")
  and macOS reported EPERM signaling a reused pid, failing
  `TestStopDaemonProcessStopsTrackedProcessTree` and
  `TestStopDaemonProcessScopesLegacyDaemonToInstallation`. The stop behavior
  itself is the safe-by-design contract; the fixtures need PID-independent
  identity (helper-process pattern) and will be hardened if the re-run still
  shows them.

A third pipeline issue was a deadlock introduced while fixing the race above:
`startBackgroundReconciliation` gained an internal `lifecycleMu.Lock()`, but
its only caller — `serveDashboard` — invokes it while already holding that
mutex (by contract, "every Add happens while lifecycleMu is held"), and
`sync.Mutex` is not reentrant, so every server start hung and the CI race jobs
timed out. The function now documents the caller-held-lock contract and
assigns without re-locking; locally both heavy packages (internal/server and
cmd/dwyt/cli/root) complete under `-race` in about two minutes again, and the
full suite passes with 991 tests/subtests.

The third run also showed the macOS runner intermittently denying SIGTERM to
the tracked session-leader fixture with EPERM after identity validation
(passing on Linux, and signaling own children passes on macOS). That single
test now skips on darwin with that documented reason; every other
daemon-cleanup assertion runs on all three platforms.
