#!/usr/bin/env bash
set -euo pipefail

tag=$1
out=$2
repository=${GITHUB_REPOSITORY:-Aquitano/aqt-rig}
mkdir -p "$out"
git archive --prefix=argus/ --format=tar.gz -o "$out/argus-source.tar.gz" HEAD:hub
# From a subdirectory Git can succeed with an archive containing only argus/.
tar -tzf "$out/argus-source.tar.gz" argus/Dockerfile argus/package.json argus/src/server/main.ts > /dev/null

owner=$(printf '%s' "${repository%%/*}" | tr '[:upper:]' '[:lower:]')
image="ghcr.io/$owner/argus:$tag"
sed "s|^    build: [.]$|    image: $image|" hub/compose.yaml > "$out/argus-compose.yaml"
grep -Fxq "    image: $image" "$out/argus-compose.yaml"

pins="$out/argus-release.ts"
echo 'export const release = {' > "$pins"
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    key="${os/darwin/mac}_$arch"
    name="argus-worker-$key"
    if [[ $os == windows ]]; then name+=.exe; fi
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X main.version=$tag" -o "$out/$name" ./cmd/argus-worker
    sha=$(sha256sum < "$out/$name")
    printf '  %s: { url: "https://github.com/%s/releases/download/%s/%s", sha256: "%s" },\n' \
      "$key" "$repository" "$tag" "$name" "${sha%% *}" >> "$pins"
  done
done
echo '} as const;' >> "$pins"
(cd "$out" && sha256sum argus-worker-* argus-release.ts argus-source.tar.gz argus-compose.yaml > argus-checksums.txt)
# The Go build embeds this file from the source tree. Rust can take the pins directly.
if [[ ${3:-} != --no-embed ]]; then
  cp "$pins" internal/rigts/lib/argus/release.ts
fi
