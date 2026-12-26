#!/usr/bin/env bash
set -euo pipefail
case "$RUNNER_OS" in
  Linux) os=linux ;;
  macOS) os=darwin ;;
  Windows) os=windows ;;
  *) exit 2 ;;
esac
case "$RUNNER_ARCH" in
  X64) arch=amd64 ;;
  ARM64) arch=arm64 ;;
  *) exit 2 ;;
esac
dir=${2:-release}
mkdir "$dir"
cd "$dir"
gh release download "${1:?expected a release tag}" --repo Aquitano/aqt-rig --pattern "aqt-rig_*_${os}_${arch}.*" --pattern checksums.txt
archives=(aqt-rig_*)
test "${#archives[@]}" = 1
archive=${archives[0]}
awk -v file="$archive" '$2 == file { print }' checksums.txt | if [[ "$os" == darwin ]]; then shasum -a 256 -c -; else sha256sum -c -; fi
if [[ "$os" == windows ]]; then 7z x -y "$archive"; else tar -xzf "$archive"; fi
