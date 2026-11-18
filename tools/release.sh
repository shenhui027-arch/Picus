#!/usr/bin/env bash
# Builds the platform release and its recommended Edge release under dist/.
# --bundle saves platform images and the Edge OCI index as separate offline files.
# Usage: tools/release.sh <version> [--bundle] [--quick]
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"

usage() { echo "用法：tools/release.sh <版本号，如 1.2.0> [--bundle] [--quick]" >&2; exit 2; }
V=${1:-}
[ -n "$V" ] || usage
shift
BUNDLE=""
for arg in "$@"; do
  case $arg in --bundle) BUNDLE=1 ;; --quick) ;; *) echo "未知参数：$arg" >&2; usage ;; esac
done
# A fixed version only: install.sh pins exactly this tag and upgrade compares it.
[[ $V =~ ^[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?$ ]] || { echo "版本号格式不正确（不能用 latest）：$V" >&2; exit 2; }

host_arch=$(docker info --format '{{.Architecture}}')
case $host_arch in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "不支持的构建机架构：$host_arch" >&2; exit 1 ;;
esac

command -v jq > /dev/null || { echo "发布需要 jq 读取和写入 deploy/edge/release.json。" >&2; exit 1; }
mkdir -p dist
LOCK=dist/.edge-release.lock
mkdir "$LOCK" || { echo "无法取得发布锁 $LOCK。" >&2; exit 1; }
WORK=""
trap '[ -z "$WORK" ] || rm -rf "$WORK"; rmdir "$LOCK"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
WORK=$(mktemp -d dist/.picus-release.XXXXXX)

# shellcheck source=tools/edge-inputs.sh
. tools/edge-inputs.sh
edge_base_images
INPUTS=$(edge_inputs)
RECORD=deploy/edge/release.json
EV=$(jq -er '.version' "$RECORD")
[[ $EV =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || { echo "Edge 版本号不正确：$EV" >&2; exit 1; }
PREVIOUS_INPUTS=$(jq -er '.inputs' "$RECORD")
[[ -z $PREVIOUS_INPUTS || $PREVIOUS_INPUTS =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "$RECORD 的 inputs 无效。" >&2; exit 1; }
NEW_EDGE=""
if [ "$INPUTS" != "$PREVIOUS_INPUTS" ]; then
  [ -z "$PREVIOUS_INPUTS" ] || EV=${EV%.*}.$(( ${EV##*.} + 1 ))
  NEW_EDGE=1
fi

EDGE_NAME=picus-edge-$EV
EDGE_OUT=dist/$EDGE_NAME
EDGE_FILES=$WORK/edge-binaries
mkdir -p "$EDGE_FILES"

if [ -z "$NEW_EDGE" ] && [ -d "$EDGE_OUT" ]; then
  for archive in "$EDGE_NAME-oci.tar" "$EDGE_NAME-linux-amd64.tar.gz" "$EDGE_NAME-linux-arm64.tar.gz"; do
    [ -s "$EDGE_OUT/$archive" ] || { echo "Edge 产物缺失：$EDGE_OUT/$archive" >&2; exit 1; }
  done
  (cd "$EDGE_OUT" && sha256sum -c SHA256SUMS > /dev/null)
  cp "$EDGE_OUT"/picus-edge-linux-{amd64,arm64} "$EDGE_FILES/"
  EDGE_SOURCE=$EDGE_OUT
else
  EDGE_SOURCE=$WORK/$EDGE_NAME
  mkdir -p "$EDGE_SOURCE"
  BUILDER=picus-edge-release
  if ! docker buildx inspect "$BUILDER" > /dev/null 2>&1; then
    docker buildx create --name "$BUILDER" --driver docker-container > /dev/null
  fi
  edge_build=(docker buildx build --builder "$BUILDER" -f deploy/Dockerfile
    --build-arg EDGE_GO_IMAGE="$EDGE_GO_IMAGE" --build-arg EDGE_BASE_IMAGE="$EDGE_BASE_IMAGE" --build-arg EDGE_VERSION="$EV"
    --build-arg SOURCE_DATE_EPOCH=0 --provenance=false --sbom=false)
  [ -z "${GOPROXY:-}" ] || edge_build+=(--build-arg GOPROXY="$GOPROXY")
  "${edge_build[@]}" --target edge-binaries --platform "linux/$ARCH" -o "type=local,dest=$EDGE_FILES" .
fi

amd64=$(sha256sum < "$EDGE_FILES/picus-edge-linux-amd64")
arm64=$(sha256sum < "$EDGE_FILES/picus-edge-linux-arm64")
amd64=sha256:${amd64%% *}
arm64=sha256:${arm64%% *}
if [ -z "$NEW_EDGE" ]; then
  if ! jq -e --arg amd64 "$amd64" --arg arm64 "$arm64" \
    '.binaries == {"linux-amd64": $amd64, "linux-arm64": $arm64}' "$RECORD" > /dev/null; then
    echo "Edge $EV 的二进制校验和与发布记录不符，构建不可复现。" >&2
    exit 1
  fi
else
  jq -n --arg version "$EV" --arg inputs "$INPUTS" --arg amd64 "$amd64" --arg arm64 "$arm64" \
    '{version: $version, inputs: $inputs, binaries: {"linux-amd64": $amd64, "linux-arm64": $arm64}}' > "$WORK/release.json"
fi

# Git Bash marks binary mode with " *", which busybox sha256sum -c may not read.
checksums() (
  cd "$1"
  # shellcheck disable=SC2094  # exclude only the manifest being written, so nested manifests are covered
  find . -type f ! -path './SHA256SUMS' | sed 's#^\./##' | LC_ALL=C sort | xargs sha256sum | sed 's/ \*/  /' > SHA256SUMS
)

if [ "$EDGE_SOURCE" != "$EDGE_OUT" ]; then
  cp "$EDGE_FILES"/picus-edge-linux-{amd64,arm64} "$EDGE_SOURCE/"
  "${edge_build[@]}" --target edge --platform linux/amd64,linux/arm64 -t "picus/picus-edge:$EV" \
    -o "type=oci,dest=$EDGE_SOURCE/$EDGE_NAME-oci.tar,rewrite-timestamp=true" .
  for edge_arch in amd64 arm64; do
    # Export a docker-loadable archive without replacing any tags in the build host's image store.
    "${edge_build[@]}" --target edge --platform "linux/$edge_arch" -t "picus/picus-edge:$EV" \
      -o "type=docker,dest=$WORK/edge-image.tar,rewrite-timestamp=true" .
    gzip -n -c "$WORK/edge-image.tar" > "$EDGE_SOURCE/$EDGE_NAME-linux-$edge_arch.tar.gz"
    rm "$WORK/edge-image.tar"
  done
  checksums "$EDGE_SOURCE"
  if [ -d "$EDGE_OUT" ]; then
    if ! cmp -s "$EDGE_SOURCE/SHA256SUMS" "$EDGE_OUT/SHA256SUMS" ||
      ! (cd "$EDGE_OUT" && sha256sum -c SHA256SUMS > /dev/null); then
      echo "$EDGE_OUT 已有不同的 Edge 产物，不能覆盖同版本。" >&2
      exit 1
    fi
    EDGE_SOURCE=$EDGE_OUT
  fi
fi

# shellcheck source=tools/build-cache.sh
. tools/build-cache.sh
export DOCKER_BUILDKIT=1
pull_base_images deploy/Dockerfile
printf '%s\n' "$EV" > "$EDGE_FILES/EDGE_VERSION"
build_args=(--build-arg VERSION="$V" --build-context "edge-binaries=$EDGE_FILES")
[ -z "${GOPROXY:-}" ] || build_args+=(--build-arg GOPROXY="$GOPROXY")
docker build -f deploy/Dockerfile --platform "linux/$ARCH" "${build_args[@]}" -t "picus/picus:$V" .

NAME=picus-$V-linux-$ARCH
OUT=$WORK/$NAME
mkdir -p "$OUT/images"
cp deploy/install.sh deploy/application.template.yaml deploy/compose.yaml deploy/compose.release.yaml deploy/compose.external-observability.yaml \
  deploy/compose.datadir.yaml "$OUT/"
chmod 755 "$OUT/install.sh"
cp -R deploy/config "$OUT/config"
# The rule tests and the development stack's settings are not part of an installation.
rm -rf "$OUT/config/rules/tests" "$OUT/config/dev"
echo "$V" > "$OUT/VERSION"
cp "$EDGE_FILES/EDGE_VERSION" "$OUT/EDGE_VERSION"
cp -R "$EDGE_SOURCE" "$OUT/edge"
docker save "picus/picus:$V" | gzip > "$OUT/images/picus-$V.tar.gz"
checksums "$OUT"
tar -C "$WORK" -czf "$WORK/$NAME.tar.gz" "$NAME"

if [ -n "$BUNDLE" ]; then
  bundle=picus-$V-images-$ARCH.tar.gz
  sh "$OUT/install.sh" bundle --output "$WORK/$bundle"
fi

if [ "$EDGE_SOURCE" != "$EDGE_OUT" ]; then mv "$EDGE_SOURCE" "$EDGE_OUT"; fi
rm -rf "dist/$NAME"
mv "$OUT" "dist/$NAME"
mv -f "$WORK/$NAME.tar.gz" "dist/$NAME.tar.gz"
echo "发布包：dist/$NAME.tar.gz"
echo "Edge 发布目录：$EDGE_OUT"
if [ -n "$BUNDLE" ]; then
  mv -f "$WORK/$bundle" "$WORK/$bundle.sha256" "$WORK/$EDGE_NAME-oci.tar" "$WORK/$EDGE_NAME-oci.tar.sha256" dist/
  echo "离线镜像包：dist/$bundle、dist/$EDGE_NAME-oci.tar"
fi
if [ -n "$NEW_EDGE" ]; then
  mv -f "$WORK/release.json" "$RECORD"
  echo "Edge 升到 $EV，请提交 $RECORD"
fi

docker image rm -f "picus/picus:$V" >/dev/null 2>&1 || true
trim_build_cache
