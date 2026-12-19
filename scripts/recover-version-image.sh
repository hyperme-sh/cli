#!/usr/bin/env bash
# Reuse an immutable version tag from GHCR when this commit already published it.
set -euo pipefail

version_ref="${GHCR_IMAGE:?}:${VERSION_TAG:?}"
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ ]]

recover_from_registry() {
  : "${GH_TOKEN:?}"
  local work digest err_file revision
  work=$(mktemp -d "$RUNNER_TEMP/recover-docker.XXXXXX")
  export DOCKER_CONFIG="$work"
  err_file="$work/lookup.err"
  printf '%s' "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
  if ! digest=$(docker buildx imagetools inspect "$version_ref" --format '{{.Manifest.Digest}}' 2>"$err_file"); then
    case "$(<"$err_file")" in
      "ERROR: $version_ref: not found"|"$version_ref: not found"|"no such manifest: $version_ref"|"manifest unknown") return 1 ;;
      *) cat "$err_file" >&2; return 1 ;;
    esac
  fi
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
  revision=$(
    docker buildx imagetools inspect "$version_ref" --format '{{json .Image}}' |
      jq -er --arg sha "$GITHUB_SHA" '(.["linux/amd64"] // .).config.Labels["org.opencontainers.image.revision"] // empty | select(. == $sha)'
  )
  [[ "$revision" == "$GITHUB_SHA" ]]
  printf 'digest=%s\n' "$digest" >> "${GITHUB_OUTPUT:?}"
}

if recover_from_registry; then
  exit 0
fi

attempt=${GITHUB_RUN_ATTEMPT:?}
(( attempt > 1 )) || exit 0
until (( --attempt == 0 )); do
  digest=$(
    gh api --paginate "repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/attempts/$attempt/jobs?per_page=100" |
      jq -r --arg name "$PUBLICATION_JOB_NAME" --arg revision "$GITHUB_SHA" \
        --argjson run "$GITHUB_RUN_ID" --argjson attempt "$attempt" '
        .jobs[] |
        select(.run_id == $run and .run_attempt == $attempt and .head_sha == $revision and .conclusion == "success") |
        .name | split(" / ")[-1] | select(startswith($name + " ")) | ltrimstr($name + " ")
      '
  )
  if [[ -n "$digest" ]]; then
    [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
    work=$(mktemp -d "$RUNNER_TEMP/recover-docker.XXXXXX")
    export DOCKER_CONFIG="$work"
    printf '%s' "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    [[ "$(docker buildx imagetools inspect "$version_ref" --format '{{.Manifest.Digest}}')" == "$digest" ]]
    printf 'digest=%s\n' "$digest" >> "${GITHUB_OUTPUT:?}"
    exit 0
  fi
done