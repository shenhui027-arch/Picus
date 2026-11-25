#!/usr/bin/env bash
# Builds the platform release and its recommended Edge release under ${PICUS_EDGE_DIST:-dist}/.
# --bundle saves platform images and the Edge OCI index as separate offline files.
# Usage: tools/release.sh <version> [--bundle] [--allow-dirty]
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"

usage() { echo "用法：tools/release.sh <版本号，如 0.1.0 或 0.1.0-rc.1> [--bundle] [--allow-dirty]" >&2; exit 2; }
V=${1:-}
[ -n "$V" ] || usage
shift
BUNDLE=""
ALLOW_DIRTY=""
for arg in "$@"; do
  case $arg in
    --bundle) BUNDLE=1 ;;
    --allow-dirty) ALLOW_DIRTY=1 ;;
    *) echo "未知参数：$arg" >&2; usage ;;
  esac
done
# A fixed version only: install.sh pins exactly this tag and upgrade compares it.
if ! [[ $V =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]; then
  echo "版本号 $V 无效。请使用 0.1.0 或 0.1.0-rc.1 这样的 SemVer 版本号。Docker 标签不支持 +build 元数据。" >&2
  exit 2
fi

BUILD_COMMIT=$(git rev-parse HEAD)
if [ -n "$ALLOW_DIRTY" ]; then
  # About shows the first 12 characters, so keep the local-build marker at the front.
  BUILD_COMMIT="dirty-$BUILD_COMMIT"
else
  changes=$(git status --porcelain=v1 --untracked-files=all)
  if [ -n "$changes" ]; then
    printf '正式发布需要干净的工作树。本地试构建请使用 --allow-dirty。\n%s\n' "$changes" >&2
    exit 1
  fi
fi
echo "构建源码：$BUILD_COMMIT"

host_arch=$(docker info --format '{{.Architecture}}')
case $host_arch in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "不支持的构建机架构：$host_arch" >&2; exit 1 ;;
esac

RECORD=${PICUS_EDGE_RECORD:-deploy/edge/release.json}
DIST=${PICUS_EDGE_DIST:-dist}
case $RECORD in /* | [A-Za-z]:*) ;; *) RECORD="$ROOT/$RECORD" ;; esac
case $DIST in /* | [A-Za-z]:*) ;; *) DIST="$ROOT/$DIST" ;; esac
command -v jq > /dev/null || { echo "发布需要 jq 读取和写入 $RECORD。" >&2; exit 1; }
mkdir -p "$ROOT/dist" "$DIST"
LOCK=$ROOT/dist/.release.lock
mkdir "$LOCK" || { echo "无法取得发布锁 $LOCK。" >&2; exit 1; }
WORK=""
image_box=""
trap 'cd "$ROOT"; [ -z "$image_box" ] || docker rm -v "$image_box" > /dev/null 2>&1 || true; [ -z "$WORK" ] || rm -rf "$WORK"; rmdir "$LOCK"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
WORK=$(mktemp -d "$DIST/.picus-release.XXXXXX")
# Docker's bind mount in edge_inputs needs a native absolute path on Git Bash.
if [[ $OSTYPE == msys ]]; then
  WORK=$(cd "$WORK" && pwd -W)
else
  WORK=$(cd "$WORK" && pwd -P)
fi

# Use the pinned commit for all formal build inputs, including files copied into the package.
RECORD_INPUT=$RECORD
if [ -z "$ALLOW_DIRTY" ]; then
  mkdir "$WORK/source"
  git archive --format=tar "$BUILD_COMMIT" | tar -xf - -C "$WORK/source"
  cd "$WORK/source"
  if [ -z "${PICUS_EDGE_RECORD:-}" ]; then RECORD_INPUT=deploy/edge/release.json; fi
fi

# Scan and compile the same copy of the Edge inputs.
EDGE_CONTEXT=$WORK/edge-context
EDGE_DOCKERFILE=$EDGE_CONTEXT/Dockerfile
mkdir -p "$EDGE_CONTEXT"
cp -R server "$EDGE_CONTEXT/"
cp deploy/Dockerfile "$EDGE_DOCKERFILE"

# shellcheck source=tools/edge-inputs.sh
. tools/edge-inputs.sh
edge_base_images
INPUTS=$(edge_inputs)
EV=$V
# The record ties the published Edge inputs and digests to the platform version.
PREVIOUS_VERSION=$(jq -er '.version | strings' "$RECORD_INPUT")
NEW_EDGE=""
if [ "$PREVIOUS_VERSION" != "$V" ]; then
  NEW_EDGE=1
else
  PREVIOUS_INPUTS=$(jq -r '.inputs' "$RECORD_INPUT")
  if [ "$INPUTS" != "$PREVIOUS_INPUTS" ]; then
    echo "Edge $EV 已使用另一份构建输入发布，不能用同一版本号重建，请换版本号。" >&2
    exit 1
  fi
fi

EDGE_NAME=picus-edge-$EV
EDGE_OUT=$DIST/$EDGE_NAME
EDGE_SOURCE=$WORK/$EDGE_NAME
EDGE_FILES=$WORK/edge-binaries
EDGE_BINARIES=$EDGE_FILES/binaries
mkdir -p "$EDGE_BINARIES"

[ ! -L "$EDGE_OUT" ] || { echo "Edge 缓存不能是符号链接：$EDGE_OUT" >&2; exit 1; }
PUBLISH_EDGE=""
if [ -z "$NEW_EDGE" ] && [ -d "$EDGE_OUT" ]; then
  # Verify and package the same private copy of the cached release.
  mkdir -p "$EDGE_SOURCE"
  cp -P "$EDGE_OUT"/picus-edge-linux-{amd64,arm64} "$EDGE_OUT/$EDGE_NAME-oci.tar" \
    "$EDGE_OUT/$EDGE_NAME"-linux-{amd64,arm64}.tar.gz "$EDGE_OUT/SHA256SUMS" "$EDGE_SOURCE/"
  cache_link=$(find "$EDGE_OUT" "$EDGE_SOURCE" -type l -print -quit)
  [ -z "$cache_link" ] || { echo "Edge 缓存不能包含符号链接：$cache_link" >&2; exit 1; }
  (cd "$EDGE_SOURCE" && sha256sum -c SHA256SUMS > /dev/null)
  cp "$EDGE_SOURCE"/picus-edge-linux-{amd64,arm64} "$EDGE_BINARIES/"
else
  PUBLISH_EDGE=1
  mkdir -p "$EDGE_SOURCE"
  BUILDER=picus-edge-release
  if ! docker buildx inspect "$BUILDER" > /dev/null 2>&1; then
    docker buildx create --name "$BUILDER" --driver docker-container > /dev/null
  fi
  edge_build=(docker buildx build --builder "$BUILDER" -f "$EDGE_DOCKERFILE" "${edge_build_flags[@]}")
  compile_args=(--build-arg EDGE_GO_IMAGE="$EDGE_GO_IMAGE" --build-arg EDGE_VERSION="$EV")
  [ -z "${GOPROXY:-}" ] || compile_args+=(--build-arg GOPROXY="$GOPROXY")
  "${edge_build[@]}" "${compile_args[@]}" --target edge-binaries --platform "linux/$ARCH" \
    -o "type=local,dest=$EDGE_FILES" "$EDGE_CONTEXT"
  # The export pins every mtime to SOURCE_DATE_EPOCH, and BuildKit resends a build-context file only
  # when its metadata (size, mtime, mode, owner) changed. A new binary of the same size (0.1.0 -> 0.1.1)
  # would then be replaced by the builder's stale copy, so give the files a fresh mtime; the Edge
  # archives stay reproducible through rewrite-timestamp. The cached branch above copies with fresh mtimes.
  find "$EDGE_FILES" -type f -exec touch {} +
fi

file_digest() {
  local checksum
  checksum=$(sha256sum < "$1") || return 1
  printf 'sha256:%s\n' "${checksum%% *}"
}

amd64=$(file_digest "$EDGE_BINARIES/picus-edge-linux-amd64")
arm64=$(file_digest "$EDGE_BINARIES/picus-edge-linux-arm64")
binaries=$(jq -cn --arg amd64 "$amd64" --arg arm64 "$arm64" '{"linux-amd64": $amd64, "linux-arm64": $arm64}')
if [ -z "$NEW_EDGE" ] && ! jq -e --argjson actual "$binaries" '.binaries == $actual' "$RECORD_INPUT" > /dev/null; then
  echo "Edge $EV 的二进制校验和与发布记录不符。" >&2
  exit 1
fi

# Git Bash marks binary mode with " *", which busybox sha256sum -c may not read.
checksums() (
  cd "$1"
  # shellcheck disable=SC2094  # exclude only the manifest being written, so nested manifests are covered
  find . -type f ! -path './SHA256SUMS' | sed 's#^\./##' | LC_ALL=C sort | xargs sha256sum | sed 's/ \*/  /' > SHA256SUMS
)

# The release package, embedded Edge and standalone Edge must all report the same version.
assert_release_versions() {
  local actual file name="picus-edge-$V"
  for file in VERSION EDGE_VERSION; do
    if ! actual=$(cat "$OUT/$file") || [ "$actual" != "$V" ]; then
      echo "发布包的 $file 应为 $V，读取结果为 '$actual'。" >&2
      exit 1
    fi
  done
  if ! actual=$(MSYS_NO_PATHCONV=1 docker cp "$image_box:/usr/local/share/picus/edge/EDGE_VERSION" - | tar -xOf -) ||
    [ "$actual" != "$V" ]; then
    echo "平台镜像内嵌的 Edge 版本应为 $V，读取结果为 '$actual'。" >&2
    exit 1
  fi
  if ! actual=$(MSYS_NO_PATHCONV=1 docker run --rm --platform "linux/$ARCH" -v "$EDGE_BINARIES:/e:ro" \
    "$EDGE_BASE_IMAGE" "/e/picus-edge-linux-$ARCH" version) || [ "$actual" != "$V" ]; then
    echo "Edge $ARCH 二进制应报告版本 $V，实际输出为 '$actual'。" >&2
    exit 1
  fi
  if [ "${EDGE_OUT##*/}" != "$name" ] || [ "${EDGE_SOURCE##*/}" != "$name" ]; then
    echo "独立 Edge 目录名应为 $name。" >&2
    exit 1
  fi
  for file in "$name-oci.tar" "$name-linux-amd64.tar.gz" "$name-linux-arm64.tar.gz"; do
    if [ ! -f "$EDGE_SOURCE/$file" ] || [ ! -f "$OUT/edge/$file" ]; then
      echo "独立 Edge 目录或平台发布包缺少归档 $file。" >&2
      exit 1
    fi
  done
  if [ -n "$BUNDLE" ] && [ ! -f "$WORK/$name-oci.tar" ]; then
    echo "离线产物缺少 Edge 归档 $name-oci.tar。" >&2
    exit 1
  fi
}

if [ -n "$PUBLISH_EDGE" ]; then
  cp "$EDGE_BINARIES"/picus-edge-linux-{amd64,arm64} "$EDGE_SOURCE/"
  edge_export=("${edge_build[@]}" --target edge --build-arg EDGE_BASE_IMAGE="$EDGE_BASE_IMAGE"
    --build-context "edge-binaries=$EDGE_FILES" -t "$edge_image_name:$EV")
  "${edge_export[@]}" --platform "$edge_oci_platforms" \
    -o "$edge_oci_output,dest=$EDGE_SOURCE/$EDGE_NAME-oci.tar" "$EDGE_CONTEXT"
  for edge_arch in amd64 arm64; do
    # Export a docker-loadable archive without replacing any tags in the build host's image store.
    "${edge_export[@]}" --platform "linux/$edge_arch" \
      -o "$edge_docker_output,dest=$WORK/edge-image.tar" "$EDGE_CONTEXT"
    GZIP= gzip "${edge_gzip_flags[@]}" "$WORK/edge-image.tar" > "$EDGE_SOURCE/$EDGE_NAME-linux-$edge_arch.tar.gz"
    rm "$WORK/edge-image.tar"
  done
fi

oci=$(file_digest "$EDGE_SOURCE/$EDGE_NAME-oci.tar")
amd64=$(file_digest "$EDGE_SOURCE/$EDGE_NAME-linux-amd64.tar.gz")
arm64=$(file_digest "$EDGE_SOURCE/$EDGE_NAME-linux-arm64.tar.gz")
archives=$(jq -cn --arg oci "$oci" --arg amd64 "$amd64" --arg arm64 "$arm64" \
  '{"oci": $oci, "linux-amd64": $amd64, "linux-arm64": $arm64}')
if [ -z "$NEW_EDGE" ]; then
  if ! jq -e --argjson actual "$archives" '.archives == $actual' "$RECORD_INPUT" > /dev/null; then
    echo "Edge $EV 的镜像归档校验和与发布记录不符。" >&2
    exit 1
  fi
else
  jq -n --arg version "$EV" --arg inputs "$INPUTS" --argjson binaries "$binaries" --argjson archives "$archives" \
    '{version: $version, inputs: $inputs, binaries: $binaries, archives: $archives}' > "$WORK/release.json"
fi

if [ -n "$PUBLISH_EDGE" ]; then
  checksums "$EDGE_SOURCE"
  if [ -d "$EDGE_OUT" ]; then
    if ! cmp -s "$EDGE_SOURCE/SHA256SUMS" "$EDGE_OUT/SHA256SUMS" ||
      ! (cd "$EDGE_OUT" && sha256sum -c SHA256SUMS > /dev/null); then
      echo "$EDGE_OUT 已有不同的 Edge 产物，不能覆盖同版本。" >&2
      exit 1
    fi
    PUBLISH_EDGE=""
  fi
fi

# shellcheck source=tools/build-cache.sh
. tools/build-cache.sh
export DOCKER_BUILDKIT=1
pull_base_images "$EDGE_DOCKERFILE"
printf '%s\n' "$EV" > "$EDGE_BINARIES/EDGE_VERSION"
BUILD_TIME=$(date -u +%Y-%m-%dT%H:%M:%SZ)
build_args=(--build-arg VERSION="$V" --build-arg BUILD_COMMIT="$BUILD_COMMIT" --build-arg BUILD_TIME="$BUILD_TIME"
  --build-context "edge-binaries=$EDGE_FILES")
[ -z "${GOPROXY:-}" ] || build_args+=(--build-arg GOPROXY="$GOPROXY")
docker build -f "$EDGE_DOCKERFILE" --platform "linux/$ARCH" "${build_args[@]}" -t "picus/picus:$V" .
# The platform hands these binaries to hosts; refuse a package whose image carries other ones.
image_box=$(docker create "picus/picus:$V")
for edge_arch in amd64 arm64; do
  shipped=$(docker cp "$image_box:/usr/local/share/picus/edge/picus-edge-linux-$edge_arch" - | tar -xOf - | sha256sum)
  built=$(sha256sum < "$EDGE_BINARIES/picus-edge-linux-$edge_arch")
  [ "${shipped%% *}" = "${built%% *}" ] || { echo "平台镜像里的 Edge $edge_arch 二进制与本次构建不符。" >&2; exit 1; }
done

NAME=picus-$V-linux-$ARCH
OUT=$WORK/$NAME
mkdir -p "$OUT/images"
cp deploy/install.sh deploy/application.template.yaml deploy/compose.yaml deploy/compose.release.yaml deploy/compose.external-observability.yaml \
  deploy/compose.datadir.yaml "$OUT/"
chmod 755 "$OUT/install.sh"
cp -R deploy/config "$OUT/config"
# The site catalog directory: README and commented-out examples. install.sh never overwrites a site's file.
cp -R deploy/catalog.d "$OUT/catalog.d"
# The rule tests, the rule pack's sources (exporters.yml is generated from them) and the development
# stack's settings are not part of an installation.
rm -rf "$OUT/config/rules/tests" "$OUT/config/rules/pack/src" "$OUT/config/dev"
echo "$V" > "$OUT/VERSION"
printf '%s\n' "$BUILD_COMMIT" > "$OUT/BUILD_COMMIT"
cp "$EDGE_BINARIES/EDGE_VERSION" "$OUT/EDGE_VERSION"
cp -R "$EDGE_SOURCE" "$OUT/edge"
docker save "picus/picus:$V" | gzip > "$OUT/images/picus-$V.tar.gz"
checksums "$OUT"
tar -C "$WORK" -czf - "$NAME" > "$WORK/$NAME.tar.gz"

if [ -n "$BUNDLE" ]; then
  bundle=picus-$V-images-$ARCH.tar.gz
  sh "$OUT/install.sh" bundle --output "$WORK/$bundle"
fi

assert_release_versions
docker rm -v "$image_box" > /dev/null
image_box=""

if [ -n "$PUBLISH_EDGE" ]; then mv "$EDGE_SOURCE" "$EDGE_OUT"; fi
rm -rf "$DIST/$NAME"
mv "$OUT" "$DIST/$NAME"
mv -f "$WORK/$NAME.tar.gz" "$DIST/$NAME.tar.gz"
echo "发布包：$DIST/$NAME.tar.gz"
echo "Edge 发布目录：$EDGE_OUT"
if [ -n "$BUNDLE" ]; then
  mv -f "$WORK/$bundle" "$WORK/$bundle.sha256" "$WORK/$EDGE_NAME-oci.tar" "$WORK/$EDGE_NAME-oci.tar.sha256" "$DIST/"
  echo "离线镜像包：$DIST/$bundle、$DIST/$EDGE_NAME-oci.tar"
fi
if [ -n "$NEW_EDGE" ]; then
  if [ -z "$ALLOW_DIRTY" ] || [ -n "${PICUS_EDGE_RECORD:-}" ]; then
    mv -f "$WORK/release.json" "$RECORD"
    echo "已写入 Edge $EV 的发布记录：$RECORD"
  fi
fi

docker image rm -f "picus/picus:$V" >/dev/null 2>&1 || true
trim_build_cache
