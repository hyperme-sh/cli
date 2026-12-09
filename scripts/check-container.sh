#!/usr/bin/env bash
set -euo pipefail
image=${1:?Image required}
scripts_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
scratch=$(mktemp -d "${RUNNER_TEMP:-/tmp}/cli-inspect.XXXXXX")
container=
cleanup() { [[ -z "$container" ]] || docker rm "$container" >/dev/null; rm -rf -- "$scratch"; }
trap cleanup EXIT
docker save "$image" -o "$scratch/image.tar"
(
  cd -- "$scratch"
  python3 "$scripts_dir/assert-no-source-bundles.py"
  python3 "$scripts_dir/inspect-container.py"
)
bash scripts/scan-secrets.sh "$scratch/layers"
container=$(docker create "$image")
docker cp "$container:/usr/share/doc/hypermesh-cli" "$scratch/legal"
diff -r "$RUNTIME_CONTEXT/legal" "$scratch/legal"
for name in hypermesh hm; do
  docker cp "$container:/usr/local/bin/$name" "$scratch/$name"
  cmp "$RUNTIME_CONTEXT/bin/$name" "$scratch/$name"
  docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges --entrypoint "/usr/local/bin/$name" "$image" --help >/dev/null
done
