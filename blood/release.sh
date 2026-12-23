#!/bin/sh
# Builds the release <version>, such as 0.27.0, into the file <out>. BLOOD names the compiler.
set -eu
# Blood builds for processors with AVX2 unless it is told otherwise.
export BLOOD_CPU="${BLOOD_CPU:-generic}"
[ $# = 2 ] || { echo "usage: blood/release.sh <version> <out>" >&2; exit 2; }
echo "$1" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || { echo "$1 is no version, such as 0.27.0" >&2; exit 2; }
case $2 in /*) out=$2 ;; *) out=$PWD/$2 ;; esac
cd "$(dirname "$0")/.."
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/internal"
cp -R blood package.blood package.lock examples skills "$stage/"
cp -R internal/rigts "$stage/internal/"
sed "s/^const VERSION: str = .*/const VERSION: str = \"$1\"/" blood/cli/version.blood > "$stage/blood/cli/version.blood"
cd "$stage"
${BLOOD:-blood} build aqt_rig.main -o "$out"
[ "$("$out" --version)" = "aqt-rig version $1" ] || { echo "the build does not call itself $1" >&2; exit 1; }
