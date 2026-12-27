#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/platforms.sh
source "${SCRIPT_DIR}/lib/platforms.sh"

usage() {
    cat >&2 <<'EOF'
usage: release-checksums.sh write <dist-dir> <version>
       release-checksums.sh verify <dist-dir> <version>

Linux only: requires bash 4+, GNU sha256sum, and GNU find.
EOF
}

if [ "$#" -ne 3 ]; then
    usage
    exit 2
fi

mode="$1"
dist_dir="$2"
version="$3"

case "$mode" in
    write|verify) ;;
    *)
        usage
        exit 2
        ;;
esac

if [ -z "$dist_dir" ]; then
    echo "release directory argument must not be empty" >&2
    exit 2
fi
validate_release_version "$version" || exit 2
if [ ! -d "$dist_dir" ]; then
    echo "release directory does not exist: $dist_dir" >&2
    exit 1
fi
dist_dir="$(cd -- "$dist_dir" && pwd)"

load_platforms
load_release_artifacts "$version"

if [ "$mode" = "write" ]; then
    for artifact in "${RELEASE_ARTIFACTS[@]}"; do
        if [ ! -f "${dist_dir}/${artifact}" ]; then
            echo "missing release artifact: ${artifact}" >&2
            exit 1
        fi
    done
    (
        cd "$dist_dir"
        sha256sum -- "${RELEASE_ARTIFACTS[@]}" > checksums.txt
        sha256sum -c --quiet checksums.txt
    )
    echo "wrote ${dist_dir}/checksums.txt"
    exit 0
fi

# verify mode: the bundle directory must contain exactly the 13 release
# artifacts plus checksums.txt.
expected_files=("${RELEASE_ARTIFACTS[@]}" "checksums.txt")
expected_list="$(printf '%s\n' "${expected_files[@]}" | LC_ALL=C sort)"
actual_list="$(find "$dist_dir" -mindepth 1 -maxdepth 1 -printf '%f\n' | LC_ALL=C sort)"
if [ "$actual_list" != "$expected_list" ]; then
    echo "unexpected release bundle contents in ${dist_dir}" >&2
    printf 'expected:\n%s\nactual:\n%s\n' "$expected_list" "$actual_list" >&2
    exit 1
fi

checksums_file="${dist_dir}/checksums.txt"
checksum_pattern='^([0-9a-f]{64}) [ *](.+)$'
declare -A seen=()
names=()
entries=0
line_number=0
while IFS= read -r line || [ -n "$line" ]; do
    line_number=$((line_number + 1))
    if [[ ! "$line" =~ $checksum_pattern ]]; then
        echo "checksums.txt line ${line_number}: invalid format" >&2
        exit 1
    fi
    name="${BASH_REMATCH[2]}"
    if [ -n "${seen[$name]+x}" ]; then
        echo "duplicate checksums.txt entry: ${name}" >&2
        exit 1
    fi
    seen["$name"]=1
    names+=("$name")
    entries=$((entries + 1))
done < "$checksums_file"

expected_count="${#RELEASE_ARTIFACTS[@]}"
if [ "$entries" -ne "$expected_count" ]; then
    echo "checksums.txt has ${entries} entries, expected ${expected_count}" >&2
    exit 1
fi

for artifact in "${RELEASE_ARTIFACTS[@]}"; do
    if [ -z "${seen[$artifact]+x}" ]; then
        echo "checksums.txt is missing entry: ${artifact}" >&2
        exit 1
    fi
done

for name in "${names[@]}"; do
    found=0
    for artifact in "${RELEASE_ARTIFACTS[@]}"; do
        if [ "$name" = "$artifact" ]; then
            found=1
            break
        fi
    done
    if [ "$found" -ne 1 ]; then
        echo "checksums.txt has unexpected entry: ${name}" >&2
        exit 1
    fi
done

for index in "${!RELEASE_ARTIFACTS[@]}"; do
    if [ "${names[$index]}" != "${RELEASE_ARTIFACTS[$index]}" ]; then
        echo "checksums.txt entry $((index + 1)) is not in canonical order: got ${names[$index]}, expected ${RELEASE_ARTIFACTS[$index]}" >&2
        exit 1
    fi
done

(
    cd "$dist_dir"
    sha256sum -c --quiet checksums.txt
)
echo "release bundle verified: ${expected_count} artifacts plus checksums.txt"
