#!/bin/sh
# Resolve a release's Compose references against the registry, never against a local tag.
# $4 is the local image identity, $5 the digest of the saved platform config.
# Output: platform, scope, Compose name, config digest (Docker image ID), immutable source.
set -eu
cd "$1"
platform=linux/$2
for key in $(env | awk -F= '/^COMPOSE_[A-Za-z0-9_]*=/ { print $1 }'); do unset "$key"; done
export POSTGRES_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x IMAGE_TAG=$3 IMAGE_REGISTRY=''
images() {
  docker compose -f compose.yaml -f compose.release.yaml "$@" config --images
}
all=$(images)
core=$(images -f compose.external-observability.yaml)
printf '%s\n' "$all" | grep -Fxq "picus/picus:$3"
printf '%s\n' "$all" | LC_ALL=C sort -u | while read -r image; do
  scope=obs
  if printf '%s\n' "$core" | grep -Fxq "$image"; then scope=core; fi
  if [ "$image" = "picus/picus:$3" ]; then
    [ "$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$image")" = "$platform $4" ]
    printf '%s %s %s %s package\n' "$platform" "$scope" "$image" "$5"
    continue
  fi

  # Pin the selected child of a multi-architecture index, not just its mutable tag.
  repo=${image%:*}
  case $repo in */*) ;; *) repo=library/$repo ;; esac
  descriptor=$(docker buildx imagetools inspect --format '{{json .Manifest}}' "$image")
  manifest=$(printf '%s\n' "$descriptor" | jq -er --arg arch "$2" '
    if .manifests then
      [.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest]
      | if length == 1 then .[0] else error("expected one linux/" + $arch + " image") end
    else .digest end | strings | select(test("^sha256:[0-9a-f]{64}$"))')
  source=docker.io/$repo@$manifest
  metadata=$(docker buildx imagetools inspect --raw "$source")
  id=$(printf '%s\n' "$metadata" | jq -er '.config.digest | strings | select(test("^sha256:[0-9a-f]{64}$"))')
  # Check the selected config itself, even for a tag without a platform index.
  config=$(docker buildx imagetools inspect --format '{{json .Image}}' "$source")
  printf '%s\n' "$config" | jq -e --arg arch "$2" '.os == "linux" and .architecture == $arch' >/dev/null
  printf '%s %s %s %s %s\n' "$platform" "$scope" "$image" "$id" "$source"
done
