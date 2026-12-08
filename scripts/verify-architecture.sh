#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
base=${ARCH_BASE:-d682ec038cee3e2fa1f43400fbe0077f3e5f44f0}
format=$(gofmt -l internal scripts/archcheck)
if [[ -n "$format" ]]; then
  printf 'Go files need formatting:\n%s\n' "$format" >&2
  exit 1
fi
go test ./scripts/archcheck -count=1
go run ./scripts/archcheck -base "$base"
if [[ ${1:-} == --structure-only ]]; then
  exit 0
fi
go vet ./...
go build ./...
go test ./... -p 1 -count=1 -timeout 10m
