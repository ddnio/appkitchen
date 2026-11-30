#!/usr/bin/env bash
# Go test suite with the race detector, shared by CI and smoke.sh.
# Packages that launch headless Chrome run one at a time so their browsers
# don't compete for CPU; their per-test budgets assume an uncontended machine.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

CHROME_PKGS=(./checker/chromecheck ./cmd/server ./engine/bundle ./engine/orchestrator ./httpapi)
pattern="/($(IFS='|'; echo "${CHROME_PKGS[*]#./}"))\$"

go test -race -p 2 "$@" $(go list ./... | grep -vE "$pattern")
go test -race -p 1 "$@" "${CHROME_PKGS[@]}"
