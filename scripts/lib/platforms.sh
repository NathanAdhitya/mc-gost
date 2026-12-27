#!/usr/bin/env bash
# shellcheck shell=bash
# Shared release platform matrix and artifact naming helpers.

LIB_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd -- "${LIB_DIR}/../.." && pwd)"
PLATFORM_MATRIX="${REPO_ROOT}/scripts/platforms.txt"

PLATFORMS=()
RELEASE_ARTIFACTS=()

validate_release_version() {
    local version="$1"
    if [ -z "$version" ]; then
        echo "release version must not be empty" >&2
        return 1
    fi
    if [ "${#version}" -gt 128 ] ||
        [[ ! "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]*$ ]] ||
        [[ "$version" == *..* ]]; then
        echo "invalid release version (use 1-128 chars of [A-Za-z0-9._+-], starting alphanumeric, with no path traversal): ${version}" >&2
        return 1
    fi
}

load_platforms() {
    local line os arch seen=" "
    PLATFORMS=()

    if [ ! -f "$PLATFORM_MATRIX" ]; then
        echo "platform matrix not found: $PLATFORM_MATRIX" >&2
        return 1
    fi

    while IFS= read -r line || [ -n "$line" ]; do
        line="${line%%#*}"
        line="${line#"${line%%[![:space:]]*}"}"
        line="${line%"${line##*[![:space:]]}"}"
        if [ -z "$line" ]; then
            continue
        fi
        if [[ "$line" != */* ]]; then
            echo "invalid platform matrix entry (expected os/arch): $line" >&2
            return 1
        fi
        os="${line%%/*}"
        arch="${line#*/}"
        if [[ ! "$os" =~ ^[a-z0-9]+$ ]] || [[ ! "$arch" =~ ^[a-z0-9]+$ ]]; then
            echo "invalid platform matrix entry: $line" >&2
            return 1
        fi
        if [[ "$seen" == *" ${os}/${arch} "* ]]; then
            echo "duplicate platform matrix entry: ${os}/${arch}" >&2
            return 1
        fi
        seen="${seen}${os}/${arch} "
        PLATFORMS+=("${os}/${arch}")
    done < "$PLATFORM_MATRIX"

    if [ "${#PLATFORMS[@]}" -ne 6 ]; then
        echo "platform matrix must contain exactly 6 targets, found ${#PLATFORMS[@]}: $PLATFORM_MATRIX" >&2
        return 1
    fi
}

release_binary_name() {
    local variant="$1" os="$2" arch="$3"
    if [ "$os" = "windows" ]; then
        printf 'mc-gost-%s-%s-%s.exe' "$variant" "$os" "$arch"
    else
        printf 'mc-gost-%s-%s-%s' "$variant" "$os" "$arch"
    fi
}

load_release_artifacts() {
    local version="$1" variant target os arch
    validate_release_version "$version" || return 1
    RELEASE_ARTIFACTS=()
    for variant in desktop headless; do
        for target in "${PLATFORMS[@]}"; do
            os="${target%%/*}"
            arch="${target#*/}"
            RELEASE_ARTIFACTS+=("$(release_binary_name "$variant" "$os" "$arch")")
        done
    done
    RELEASE_ARTIFACTS+=("mc-gost-mod-${version}.jar")
    if [ "${#RELEASE_ARTIFACTS[@]}" -ne 13 ]; then
        echo "expected 13 release artifacts, derived ${#RELEASE_ARTIFACTS[@]}" >&2
        return 1
    fi
}
