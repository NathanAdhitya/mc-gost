#!/usr/bin/env bash
# Run the podman-compose performance suite and leave artifacts in perf/results.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mkdir -p "$here/results"

if ! command -v podman-compose >/dev/null 2>&1; then
  echo "podman-compose is required" >&2
  exit 1
fi

cd "$here"
exec podman-compose -f compose.yaml up --build --force-recreate --abort-on-container-exit
