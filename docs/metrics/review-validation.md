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

## Fresh validation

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
