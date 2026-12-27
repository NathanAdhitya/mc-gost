#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/platforms.sh
source "${SCRIPT_DIR}/lib/platforms.sh"

usage() {
    cat <<'EOF'
usage: build-release-binaries.sh [--variant desktop|headless] [--target <os>/<arch>]

Builds release binaries listed in the canonical platform matrix. VERSION and
DIST_DIR may be set in the environment (defaults: version "dev", repo dist/).
EOF
}

variant_filter=""
target_filter=""

while [ "$#" -gt 0 ]; do
    case "$1" in
        --variant)
            if [ "$#" -lt 2 ]; then
                usage >&2
                exit 2
            fi
            variant_filter="$2"
            shift 2
            ;;
        --target)
            if [ "$#" -lt 2 ]; then
                usage >&2
                exit 2
            fi
            target_filter="$2"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "unknown argument: $1" >&2
            usage >&2
            exit 2
            ;;
    esac
done

case "$variant_filter" in
    ""|desktop|headless) ;;
    *)
        echo "unsupported variant: $variant_filter" >&2
        exit 2
        ;;
esac

load_platforms

if [ -n "$target_filter" ]; then
    target_found=0
    for target in "${PLATFORMS[@]}"; do
        if [ "$target" = "$target_filter" ]; then
            target_found=1
            break
        fi
    done
    if [ "$target_found" -ne 1 ]; then
        echo "unsupported target (not in ${PLATFORM_MATRIX}): $target_filter" >&2
        exit 2
    fi
fi

if [ "${VERSION+x}" = x ]; then
    version="$VERSION"
else
    version="dev"
fi
validate_release_version "$version" || exit 2

if [ "${DIST_DIR+x}" = x ]; then
    if [ -z "$DIST_DIR" ]; then
        echo "DIST_DIR must not be empty" >&2
        exit 2
    fi
    dist_dir="$DIST_DIR"
else
    dist_dir="${REPO_ROOT}/dist"
fi
case "$dist_dir" in
    /*) ;;
    *) dist_dir="${REPO_ROOT}/${dist_dir}" ;;
esac
mkdir -p "$dist_dir"

variants=(desktop headless)
if [ -n "$variant_filter" ]; then
    variants=("$variant_filter")
fi

build_one() {
    local variant="$1" os="$2" arch="$3"
    local tags ldflags out ext=""

    if [ "$variant" = "desktop" ]; then
        tags="purego,production"
    else
        tags="headless"
    fi

    if [ "$os" = "windows" ]; then
        ext=".exe"
        ldflags="-s -w -X main.version=${version} -H windowsgui"
    else
        ldflags="-s -w -X main.version=${version}"
    fi

    out="${dist_dir}/mc-gost-${variant}-${os}-${arch}${ext}"
    echo "building ${variant} ${os}/${arch} -> ${out}" >&2
    (
        cd "$REPO_ROOT"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
            go build -tags "$tags" -trimpath -ldflags="$ldflags" \
            -o "$out" ./cmd/mc-gost
    )
}

for variant in "${variants[@]}"; do
    for target in "${PLATFORMS[@]}"; do
        if [ -n "$target_filter" ] && [ "$target" != "$target_filter" ]; then
            continue
        fi
        build_one "$variant" "${target%%/*}" "${target#*/}"
    done
done
