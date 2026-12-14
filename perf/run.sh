#!/usr/bin/env bash
# Run the podman-compose performance suite and leave artifacts in perf/results.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/.." && pwd)"
mkdir -p "$here/results"

# The image does not copy .git; pass release identity so every chart and report
# shows the exact commit and commit time.
export PERF_COMMIT="${PERF_COMMIT:-$(git -C "$repo" rev-parse --short=8 HEAD 2>/dev/null || echo unknown)}"
export PERF_COMMIT_TIME="${PERF_COMMIT_TIME:-$(git -C "$repo" log -1 --format=%cI 2>/dev/null || echo unknown)}"

if ! command -v podman-compose >/dev/null 2>&1; then
  echo "podman-compose is required" >&2
  exit 1
fi

cd "$here"
exec podman-compose -f compose.yaml up --build --force-recreate --abort-on-container-exit
