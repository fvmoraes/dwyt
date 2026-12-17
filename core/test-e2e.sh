#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
exec go test -count=1 -timeout=3m -tags=integration -run '^TestDWYTE2E$' -v ./test
