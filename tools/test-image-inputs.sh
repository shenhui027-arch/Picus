#!/bin/sh
# Real tiny tar files and a local image-store double. No daemon or network.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
. "$repo/deploy/verify-images.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' 0
cd "$work"
mkdir images blobs blobs/sha256 cache
PKG=$work DIR=$work ENVF=$work/.compose.env
VERSION=0.1.7 from=0.1.6 CMD=upgrade-check NO_OBS="" BUNDLE=""
picus=picus/picus:$VERSION db=pgvector/pgvector:pg17 obs=alpine:3.21
die() { printf '%s\n' "$*" >&2; exit 1; }
refuse() { if ("$@") >failure 2>&1; then die "未拒绝：$*"; fi; }
arch() { echo "${test_arch:-amd64}"; }
env_get() {
  case $1 in
    IMAGE_TAG) echo "${baseline:-0.1.6}" ;;
    COMPOSE_FILE) echo "${compose:-compose.yaml:compose.release.yaml}" ;;
    IMAGE_REGISTRY) echo "" ;;
  esac
}
: > "$ENVF"
printf '    image: ${IMAGE_REGISTRY:-}%s\n' "$db" "$obs" > compose.yaml
digest() { sha256sum < "$1" | awk '{print $1}'; }
config() {
  printf '{"os":"linux","architecture":"amd64","label":"%s"}' "$1" > data
  sha=$(digest data)
  cp data "blobs/sha256/$sha"
  echo "$sha"
}
p=$(config picus) d=$(config db) o=$(config obs)
cp "blobs/sha256/$p" "$p.json"
printf 'layer' > layer.tar
db_source=docker.io/pgvector/pgvector@sha256:$(digest layer.tar)
obs_source=docker.io/library/alpine@sha256:$(digest compose.yaml)
cat > images/LOCK <<EOF
linux/amd64 core $picus sha256:$p package
linux/amd64 core $db sha256:$d $db_source
linux/amd64 obs $obs sha256:$o $obs_source
EOF
cp images/LOCK original
verify_image_inputs
test_arch=arm64 refuse verify_image_inputs
baseline=0.1.5 refuse verify_image_inputs
for edit in '2d' '3p' '2s|docker.io/pgvector|docker.io/other|' '3s/amd64/arm64/' '1s/0.1.7/0.1.6/'; do
  sed "$edit" original > images/LOCK
  refuse verify_image_inputs
done
cp original images/LOCK

bundle() {
  printf '[{"Config":"%s.json","RepoTags":["%s"],"Layers":["layer.tar"]}' "$p" "$picus" > manifest.json
  if [ "$1" != missing-db ]; then
    id=$d
    [ "$1" != wrong-id ] || id=$o
    printf ',{"Config":"blobs/sha256/%s","RepoTags":["%s"],"Layers":["layer.tar"]}' "$id" "$db" >> manifest.json
  fi
  if [ "$1" != lite ]; then
    printf ',{"Config":"blobs/sha256/%s","RepoTags":["%s"],"Layers":["layer.tar"]}' "$o" "$obs" >> manifest.json
  fi
  echo ']' >> manifest.json
  z=z
  [ "$1" != plain ] || z=
  set -- "$1" manifest.json "$p.json" "blobs/sha256/$d" "blobs/sha256/$o"
  [ "$1" = missing-layer ] || set -- "$@" layer.tar
  shift
  tar "-c${z}f" "$BUNDLE" "$@"
  sha256sum "$BUNDLE" > "$BUNDLE.sha256"
}
BUNDLE=offline.tar.gz
bundle full
verify_image_inputs
bundle plain
verify_image_inputs
printf 'bad' >> "$BUNDLE"
refuse verify_image_inputs
bundle full
mv "$BUNDLE.sha256" wrong.sha256
refuse verify_image_inputs
for kind in missing-db missing-layer wrong-id lite; do
  bundle "$kind"
  refuse verify_image_inputs
done
compose=compose.external-observability.yaml verify_image_inputs
[ "$IMAGE_BUNDLE_SCOPE" = core ]

key() { printf 'cache/%s' "$(printf '%s' "$1" | tr '/:@' '___')"; }
docker() {
  case $1 in
    image)
      if [ "$2" = save ]; then
        [ "$3 $4 $5" = "--platform linux/amd64 sha256:$index_id" ] || return 1
        tar -cf - manifest.json
      else
        cat "$(key "$5")"
      fi ;;
    inspect)
      [ "$2 $3 $4" = '-f {{.Config.Image}} {{.Image}} site-db' ] || die "错误的容器筛选"
      cat actual-images ;;
    tag) cp "$(key "$2")" "$(key "$3")" ;;
    pull)
      [ "$2 $3" = "--platform linux/amd64" ] || die "错误架构"
      printf '%s\n' "$4" >> pulls
      case $4 in
        "$db_source" | mirror/"$db") pulled=$d ;;
        "$obs_source") pulled=$o ;;
        *) die "未锁定的来源 $4" ;;
      esac
      printf '%s sha256:%s\n' "${pull_platform:-linux/amd64}" "$pulled" > "$(key "$4")"
      cp "$(key "$4")" "$(key "sha256:$pulled")" ;;
    *) die "未知 Docker 调用 $*" ;;
  esac
}
platform_image() { verify_platform_id "sha256:$p"; }
compose_in() { printf '%s\n' "$picus" "$db" "$obs"; }
compose=compose.yaml refuse prepare_locked_images
grep -q '完整离线镜像包' failure
printf 'linux/amd64 sha256:%s\n' "$p" > "$(key "$picus")"
refuse verify_platform_id "sha256:$d"
CMD=bundle BUNDLE=""
verify_image_inputs
prepare_locked_bundle "$picus $db $obs"
[ "$(cat pulls)" = "$(printf '%s\n' "$db_source" "$obs_source")" ]
cp "$(key "$db")" good
printf 'linux/amd64 sha256:%s\n' "$o" > "$(key "$db")"
CMD=upgrade
verify_image_inputs
prepare_locked_images
cmp good "$(key "$db")"
[ "$(wc -l < pulls)" -eq 2 ]
BUNDLE=offline.tar.gz
bundle full
verify_image_inputs
printf 'linux/arm64 sha256:%s\n' "$d" > "$(key "$db")"
refuse prepare_locked_images
[ "$(wc -l < pulls)" -eq 2 ]
cp good "$(key "$db")"
prepare_locked_images
BUNDLE=""
printf 'linux/arm64 sha256:%s\n' "$d" > "$(key "sha256:$d")"
pull_platform=linux/arm64 refuse prepare_image_set mirror/ "mirror/$db"
prepare_image_set mirror/ "mirror/$db"
cmp good "$(key "mirror/$db")"
echo '通过：镜像来源、架构、基线、完整及精简归档、空缓存和同名旧镜像'

# The old tag is already stale, while the running database still uses the
# original ID. Preserve those two facts for different failure paths.
dc() {
  case $* in
    'config --images') printf '%s\n' "picus/picus:$from" "$db" "$obs" "$obs" ;;
    'ps -aq') printf '%s\n' site-db site-setup ;;
    *) die "未知 compose 调用 $*" ;;
  esac
}
old_db=$(config previous)
printf 'linux/amd64 sha256:%s\n' "$old_db" > "$(key "sha256:$old_db")"
printf '%s sha256:%s\n' "$db" "$old_db" "$obs" "$o" "$obs" "$o" unrelated:1 "$p" > actual-images
cp actual-images original-images
printf '%s sha256:%s\n' "$db" "$o" >> actual-images
refuse site_dependency_images before
cp original-images actual-images
cp "$(key "$obs")" "$(key "$db")"
before=$(site_dependency_images before)
cp good "$(key "$db")"
restore_failed_dependencies "$before"
cmp "$(key "$obs")" "$(key "$db")"
cp good "$(key "$db")"
mkdir backup
save_dependency_images "$work/backup" "$before"
check_dependency_images "$work/backup" "$work"
grep -Fxq "$db sha256:$old_db sha256:$d" backup/DEPENDENCY_IMAGES
cp backup/DEPENDENCY_IMAGES saved
sed '1d' saved > backup/DEPENDENCY_IMAGES
refuse check_dependency_images "$work/backup" "$work"
cp saved backup/DEPENDENCY_IMAGES
mv "$(key "sha256:$old_db")" old-image
refuse check_dependency_images "$work/backup" "$work"
mv old-image "$(key "sha256:$old_db")"
cp "$(key "$picus")" "$(key "$db")"
refuse restore_failed_dependencies "$before"
refuse check_dependency_images "$work/backup" "$work"
refuse restore_dependency_images "$work/backup"
cmp "$(key "$picus")" "$(key "$db")"
cp good "$(key "$db")"
restore_dependency_images "$work/backup"
cmp "$(key "sha256:$old_db")" "$(key "$db")"
sed "s/$old_db/$d/" original-images > actual-images
refuse verify_dependency_images "$work/backup"
cp original-images actual-images
verify_dependency_images "$work/backup"
echo '通过：升级中止复原原标签，回退复原原容器镜像，拒绝覆盖外部改动'

# A containerd store addresses an index by its engine ID. The release still
# pins the platform config and rollback must keep a taggable local ID.
index_id=$(digest original)
printf 'linux/amd64 sha256:%s\n' "$index_id" > "$(key "sha256:$index_id")"
cp "$(key "sha256:$index_id")" "$(key "$db")"
printf '[{"Config":"blobs/sha256/%s","RepoTags":null}]' "$d" > manifest.json
image_matches "$db" "sha256:$d"
refuse image_matches "$db" "sha256:$o"
cp "$(key "$obs")" "$(key "mirror/$db")"
BUNDLE=offline.tar.gz prepare_image_set mirror/ "mirror/$db"
cmp "$(key "sha256:$index_id")" "$(key "mirror/$db")"
[ "$(dependency_tag_id "$db" "sha256:$old_db" "sha256:$d" locked)" = "sha256:$index_id" ]
refuse dependency_tag_id "$db" "sha256:$old_db" "sha256:$d"
printf '[{"Config":"blobs/sha256/%s"},{"Config":"blobs/sha256/%s"}]' "$d" "$o" > manifest.json
refuse image_matches "$db" "sha256:$d"
echo '通过：多架构存储按目标平台的配置核验，标签和回退使用本地镜像身份'
