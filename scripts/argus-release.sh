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

# The six native builds have already placed their executables here.
node scripts/build-worker.ts "$out" pins "$tag" > "$out/argus-release.ts"
(cd "$out" && sha256sum argus-worker-* argus-release.ts argus-source.tar.gz argus-compose.yaml > argus-checksums.txt)
