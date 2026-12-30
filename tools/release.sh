#!/bin/sh
# Builds the platform release and its recommended Edge release under ${PICUS_EDGE_DIST:-dist}/.
# --bundle saves platform images and the Edge OCI index as separate offline files.
# Usage: tools/release.sh <version> [--bundle] [--allow-dirty] [--force-rebuild]
set -eu
ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"

usage() { echo "用法：tools/release.sh <目标版本或其预发布版本> [--bundle] [--allow-dirty] [--force-rebuild]，目标版本见 tools/release-version。" >&2; exit 2; }
V=${1:-}
[ -n "$V" ] || usage
shift
BUNDLE=""
ALLOW_DIRTY=""
FORCE_REBUILD=""
for arg in "$@"; do
  case $arg in
    --bundle) BUNDLE=1 ;;
    --allow-dirty) ALLOW_DIRTY=1 ;;
    --force-rebuild) FORCE_REBUILD=1 ;;
    *) echo "未知参数：$arg" >&2; usage ;;
  esac
done
# A fixed version only: install.sh pins exactly this tag and upgrade compares it.
case $V in *[!0-9a-zA-Z.-]*) usage ;; esac
if ! printf '%s\n' "$V" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$' ||
  { [ "${V%%-*}" != "$V" ] && printf '%s\n' "${V#*-}" | grep -Eq '(^|\.)0[0-9]+(\.|$)'; }; then
  echo "版本号 $V 无效。请使用 tools/release-version 中的目标版本，或追加 -0.local.1、-rc.1 等 SemVer 预发布后缀。数字段不能带前导零。" >&2
  exit 2
fi

# A published version is immutable, even for a forced local rebuild.
existing_tag=$(git tag --list "v$V")
if [ -n "$existing_tag" ]; then
  echo "标签 v$V 已存在。请换用新的版本号或预发布版本。" >&2
  exit 1
fi
BUILD_COMMIT=$(git rev-parse HEAD)
# A preview must sort below the release it validates. Never borrow the next
# patch number to get a new Docker tag: the installed site could not upgrade.
if [ -n "$ALLOW_DIRTY" ]; then
  TARGET=$(cat tools/release-version)
else
  TARGET=$(git show "$BUILD_COMMIT:tools/release-version")
fi
if [ "${V%%-*}" != "$TARGET" ]; then
  echo "当前源码的目标版本是 $TARGET。试构建请用 $TARGET-0.local.<序号>，候选版请用 $TARGET-rc.<序号>。" >&2
  exit 2
fi
if [ "$V" = "$TARGET" ] && [ -n "$ALLOW_DIRTY" ]; then
  echo "工作树试构建不能使用正式版本号 $TARGET，请使用预发布版本号。" >&2
  exit 2
fi
COMMIT_TIME=$(TZ=UTC git log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd "$BUILD_COMMIT")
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
# Different output directories in this checkout share the Edge release record.
LOCK=$ROOT/dist/.release.lock
mkdir "$LOCK" || { echo "无法取得发布锁 $LOCK。" >&2; exit 1; }
WORK=""
image_box=""
trap 'cd "$ROOT"; [ -z "$image_box" ] || docker rm -v "$image_box" > /dev/null 2>&1 || true; [ -z "$WORK" ] || rm -rf "$WORK"; rmdir "$LOCK"' 0
trap 'exit 130' INT
trap 'exit 143' TERM
WORK=$(mktemp -d "$DIST/.picus-release.XXXXXX")
# Docker's bind mount in edge_inputs needs a native absolute path on Git Bash.
WORK=$(cd "$WORK" && { pwd -W 2>/dev/null || pwd -P; })

NAME=picus-$V-linux-$ARCH
PLATFORM_RECORD=$DIST/$NAME.release.json
PLATFORM_ARCHIVE=$DIST/$NAME.tar.gz
PLATFORM_DIR=$DIST/$NAME
EDGE_NAME=picus-edge-$V
EDGE_OUT=$DIST/$EDGE_NAME
bundle=picus-$V-images-$ARCH.tar.gz

file_digest() {
  checksum=$(sha256sum < "$1") || return 1
  printf 'sha256:%s\n' "${checksum%% *}"
}

platform_conflict() {
  printf '%s\n' "$NAME：$1。现有发布产物未替换，请换版本号；开发试构建可用 --force-rebuild。" >&2
  exit 1
}

assert_digest() {
  [ -f "$1" ] && [ ! -L "$1" ] && [ "$(file_digest "$1")" = "$2" ]
}

verify_platform() {
  jq -e --arg version "$V" --arg arch "$ARCH" --arg commit "$BUILD_COMMIT" '
    .version == $version and .arch == $arch and .commit == $commit and
    (.image_id | test("^sha256:[0-9a-f]{64}$"))
  ' "$PLATFORM_RECORD" > /dev/null ||
    platform_conflict "发布记录中的版本、架构、源码提交或镜像 ID 不匹配"
  archive_digest=$(jq -er '.archive_digest | strings' "$PLATFORM_RECORD") ||
    platform_conflict "发布记录缺少平台包摘要"
  manifest_digest=$(jq -er '.manifest_digest | strings' "$PLATFORM_RECORD") ||
    platform_conflict "发布记录缺少平台目录摘要"
  image_lock_digest=$(jq -er '.image_lock_digest | strings' "$PLATFORM_RECORD") ||
    platform_conflict "发布记录缺少镜像清单摘要"
  assert_digest "$PLATFORM_ARCHIVE" "$archive_digest" ||
    platform_conflict "平台包缺失或摘要与发布记录不符"
  # Older local builds predate this companion file. Never replace a conflicting one on reuse.
  if [ -e "$PLATFORM_ARCHIVE.sha256" ] || [ -L "$PLATFORM_ARCHIVE.sha256" ]; then
    [ -f "$PLATFORM_ARCHIVE.sha256" ] && [ ! -L "$PLATFORM_ARCHIVE.sha256" ] &&
      awk -v sha="${archive_digest#sha256:}" -v name="$NAME.tar.gz" \
        'NR != 1 || NF != 2 || $1 != sha || $2 != name {exit 1} END {if (NR != 1) exit 1}' "$PLATFORM_ARCHIVE.sha256" ||
      platform_conflict "平台包独立校验文件与发布记录不符"
  fi
  [ -d "$PLATFORM_DIR" ] && [ ! -L "$PLATFORM_DIR" ] &&
    [ -z "$(find "$PLATFORM_DIR" -type l -print -quit)" ] &&
    assert_digest "$PLATFORM_DIR/images/LOCK" "$image_lock_digest" &&
    assert_digest "$PLATFORM_DIR/SHA256SUMS" "$manifest_digest" &&
    (cd "$PLATFORM_DIR" && sha256sum -c SHA256SUMS > /dev/null &&
      [ "$(find . -type f ! -path './SHA256SUMS' | wc -l)" -eq "$(wc -l < SHA256SUMS)" ]) ||
    platform_conflict "平台发布目录缺失或内容与发布记录不符"
}

publish_bundle() {
  # The Edge OCI export is shared by both platform architectures.
  edge_tar=$EDGE_NAME-oci.tar
  if [ -e "$DIST/$edge_tar" ] || [ -L "$DIST/$edge_tar" ]; then
    assert_digest "$DIST/$edge_tar" "$(file_digest "$WORK/$edge_tar")" ||
      platform_conflict "已有 Edge OCI 归档的摘要不同"
  else
    mv "$WORK/$edge_tar" "$DIST/$edge_tar"
  fi
  mv -f "$WORK/$bundle" "$WORK/$bundle.sha256" "$WORK/$edge_tar.sha256" "$DIST/"
  echo "离线镜像包：$DIST/$bundle、$DIST/$EDGE_NAME-oci.tar"
}

if [ -z "$FORCE_REBUILD" ]; then
  if [ -f "$PLATFORM_RECORD" ] && [ ! -L "$PLATFORM_RECORD" ]; then
    [ -z "$ALLOW_DIRTY" ] || platform_conflict "工作树构建不能按提交确认内容相同"
    verify_platform
    if [ -n "$BUNDLE" ]; then
      bundle_digest=$(jq -r '.bundle_digest // empty' "$PLATFORM_RECORD")
      if [ -n "$bundle_digest" ]; then
        assert_digest "$DIST/$bundle" "$bundle_digest" &&
          assert_digest "$DIST/$EDGE_NAME-oci.tar" "$(file_digest "$PLATFORM_DIR/edge/$EDGE_NAME-oci.tar")" &&
          (cd "$DIST" && sha256sum -c "$bundle.sha256" "$EDGE_NAME-oci.tar.sha256" > /dev/null) ||
          platform_conflict "离线镜像包缺失或摘要与发布记录不符"
        echo "复用离线镜像包：$DIST/$bundle、$DIST/$EDGE_NAME-oci.tar"
      else
        [ ! -e "$DIST/$bundle" ] && [ ! -L "$DIST/$bundle" ] ||
          platform_conflict "已有离线镜像包缺少发布记录"
        # Bundle from the original tarball after verifying its digest.
        tar -xzf - -C "$WORK" < "$PLATFORM_ARCHIVE"
        sh "$WORK/$NAME/install.sh" bundle --output "$WORK/$bundle"
        jq --arg digest "$(file_digest "$WORK/$bundle")" '.bundle_digest = $digest' "$PLATFORM_RECORD" > "$WORK/platform.json"
        publish_bundle
        mv -f "$WORK/platform.json" "$PLATFORM_RECORD"
      fi
    fi
    echo "复用已验证的平台发布包：$PLATFORM_ARCHIVE"
    exit 0
  fi
  for path in "$PLATFORM_RECORD" "$PLATFORM_ARCHIVE" "$PLATFORM_ARCHIVE.sha256" "$PLATFORM_DIR" "$DIST/$bundle"; do
    [ ! -e "$path" ] && [ ! -L "$path" ] || platform_conflict "旧产物缺少平台发布记录"
  done
else
  if [ -L "$PLATFORM_DIR" ] || { [ -e "$PLATFORM_DIR" ] && [ ! -d "$PLATFORM_DIR" ]; }; then
    platform_conflict "平台发布目录类型不正确"
  fi
  for path in "$PLATFORM_RECORD" "$PLATFORM_ARCHIVE" "$PLATFORM_ARCHIVE.sha256" "$DIST/$bundle"; do
    if [ -L "$path" ] || { [ -e "$path" ] && [ ! -f "$path" ]; }; then
      platform_conflict "平台产物类型不正确：$path"
    fi
  done
  [ ! -f "$DIST/$bundle" ] || BUNDLE=1
fi

# Use the pinned commit for all formal build inputs, including files copied into the package.
RECORD_INPUT=$RECORD
if [ -z "$ALLOW_DIRTY" ]; then
  mkdir "$WORK/source"
  git archive --format=tar -o "$WORK/source.tar" "$BUILD_COMMIT"
  # Pass archives on stdin so GNU tar never treats a Windows drive letter as a remote host.
  tar -xf - -C "$WORK/source" < "$WORK/source.tar"
  rm "$WORK/source.tar"
  cd "$WORK/source"
  if [ -z "${PICUS_EDGE_RECORD:-}" ]; then RECORD_INPUT=deploy/edge/release.json; fi
fi
# Keep each preview's checksums alongside its artifacts. The tracked record
# belongs to the last release and must not dirty a subsequent candidate build.
if [ "$V" != "$TARGET" ] && [ -z "${PICUS_EDGE_RECORD:-}" ]; then
  RECORD=$DIST/$EDGE_NAME.release.json
  if [ -f "$RECORD" ]; then RECORD_INPUT=$RECORD; fi
fi

# Scan and compile the same copy of the Edge inputs.
EDGE_CONTEXT=$WORK/edge-context
EDGE_DOCKERFILE=$EDGE_CONTEXT/Dockerfile
mkdir -p "$EDGE_CONTEXT"
cp -R server "$EDGE_CONTEXT/"
cp deploy/Dockerfile "$EDGE_DOCKERFILE"

# The Edge input scanner is shared with the standalone Edge release tooling.
EDGE_CONTEXT="$EDGE_CONTEXT" EDGE_DOCKERFILE="$EDGE_DOCKERFILE" bash -eu -o pipefail -c '
  . tools/edge-inputs.sh
  edge_base_images
  if [[ -n ${PICUS_VERIFY_RUN:-} ]]; then
    # Scope the scanner to the verification run, including its two Go cache mounts.
    docker() {
      if [[ $1 != run ]]; then command docker "$@"; return; fi
      shift
      local arg
      local -a args=(run --name "$PICUS_VERIFY_RUN-edge-inputs" --label picus.verify=install --label "picus.verify.run=$PICUS_VERIFY_RUN")
      for arg; do
        case $arg in
          picus-gomod:*|picus-gocache:*) arg=$PICUS_VERIFY_RUN-${arg#picus-} ;;
        esac
        args+=("$arg")
      done
      command docker "${args[@]}"
    }
  fi
  inputs=$(edge_inputs)
  printf "%s\n" "$inputs" "$EDGE_GO_IMAGE" "$EDGE_BASE_IMAGE" "${edge_build_flags[*]}" \
    "$edge_oci_platforms" "$edge_oci_output" "$edge_docker_output" "${edge_gzip_flags[*]}" "$edge_image_name"
' > "$WORK/edge-inputs"
{
  IFS= read -r INPUTS
  IFS= read -r EDGE_GO_IMAGE
  IFS= read -r EDGE_BASE_IMAGE
  IFS= read -r edge_build_flags
  IFS= read -r edge_oci_platforms
  IFS= read -r edge_oci_output
  IFS= read -r edge_docker_output
  IFS= read -r edge_gzip_flags
  IFS= read -r edge_image_name
} < "$WORK/edge-inputs"

edge_build() {
  # The shared flags above contain only fixed arguments without spaces.
  # shellcheck disable=SC2086
  docker buildx build --builder "$BUILDER" -f "$EDGE_DOCKERFILE" $edge_build_flags "$@"
}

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

EDGE_SOURCE=$WORK/$EDGE_NAME
EDGE_FILES=$WORK/edge-binaries
EDGE_BINARIES=$EDGE_FILES/binaries
mkdir -p "$EDGE_BINARIES"

[ ! -L "$EDGE_OUT" ] || { echo "Edge 缓存不能是符号链接：$EDGE_OUT" >&2; exit 1; }
PUBLISH_EDGE=""
if [ -z "$NEW_EDGE" ] && [ -d "$EDGE_OUT" ]; then
  # Verify and package the same private copy of the cached release.
  mkdir -p "$EDGE_SOURCE"
  cp -P "$EDGE_OUT/picus-edge-linux-amd64" "$EDGE_OUT/picus-edge-linux-arm64" "$EDGE_OUT/$EDGE_NAME-oci.tar" \
    "$EDGE_OUT/$EDGE_NAME-linux-amd64.tar.gz" "$EDGE_OUT/$EDGE_NAME-linux-arm64.tar.gz" "$EDGE_OUT/SHA256SUMS" "$EDGE_SOURCE/"
  cache_link=$(find "$EDGE_OUT" "$EDGE_SOURCE" -type l -print -quit)
  [ -z "$cache_link" ] || { echo "Edge 缓存不能包含符号链接：$cache_link" >&2; exit 1; }
  (cd "$EDGE_SOURCE" && sha256sum -c SHA256SUMS > /dev/null)
  cp "$EDGE_SOURCE/picus-edge-linux-amd64" "$EDGE_SOURCE/picus-edge-linux-arm64" "$EDGE_BINARIES/"
else
  PUBLISH_EDGE=1
  mkdir -p "$EDGE_SOURCE"
  BUILDER=${PICUS_VERIFY_RUN:-picus-edge-release}
  if [ -n "${PICUS_VERIFY_RUN:-}" ]; then
    docker buildx inspect "$BUILDER" > /dev/null
  elif ! docker buildx inspect "$BUILDER" > /dev/null 2>&1; then
    docker buildx create --name "$BUILDER" --driver docker-container > /dev/null
  fi
  set -- --build-arg EDGE_GO_IMAGE="$EDGE_GO_IMAGE" --build-arg EDGE_VERSION="$EV"
  [ -z "${GOPROXY:-}" ] || set -- "$@" --build-arg GOPROXY="$GOPROXY"
  edge_build "$@" --target edge-binaries --platform "linux/$ARCH" \
    -o "type=local,dest=$EDGE_FILES" "$EDGE_CONTEXT"
  # The export pins every mtime to SOURCE_DATE_EPOCH, and BuildKit resends a build-context file only
  # when its metadata (size, mtime, mode, owner) changed. A new binary of the same size (0.1.0 -> 0.1.1)
  # would then be replaced by the builder's stale copy, so give the files a fresh mtime; the Edge
  # archives stay reproducible through rewrite-timestamp. The cached branch above copies with fresh mtimes.
  find "$EDGE_FILES" -type f -exec touch {} +
fi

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
  find . -type f ! -path './SHA256SUMS' > "$WORK/checksum-paths"
  LC_ALL=C sort "$WORK/checksum-paths" > "$WORK/checksum-paths.sorted"
  while IFS= read -r path; do
    sha256sum "${path#./}" || exit 1
  done < "$WORK/checksum-paths.sorted" > "$WORK/checksums"
  sed 's/ \*/  /' "$WORK/checksums" > SHA256SUMS
)

# The release package, embedded Edge and standalone Edge must all report the same version.
assert_release_versions() {
  name="picus-edge-$V"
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
  set --
  if [ -n "${PICUS_VERIFY_RUN:-}" ]; then
    set -- --name "$PICUS_VERIFY_RUN-edge-version" --label picus.verify=install --label "picus.verify.run=$PICUS_VERIFY_RUN"
  fi
  if ! actual=$(MSYS_NO_PATHCONV=1 docker run --rm "$@" --platform "linux/$ARCH" -v "$EDGE_BINARIES:/e:ro" \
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
  cp "$EDGE_BINARIES/picus-edge-linux-amd64" "$EDGE_BINARIES/picus-edge-linux-arm64" "$EDGE_SOURCE/"
  set -- --target edge --build-arg EDGE_BASE_IMAGE="$EDGE_BASE_IMAGE" \
    --build-context "edge-binaries=$EDGE_FILES" -t "$edge_image_name:$EV"
  edge_build "$@" --platform "$edge_oci_platforms" \
    -o "$edge_oci_output,dest=$EDGE_SOURCE/$EDGE_NAME-oci.tar" "$EDGE_CONTEXT"
  for edge_arch in amd64 arm64; do
    # Export a docker-loadable archive without replacing any tags in the build host's image store.
    edge_build "$@" --platform "linux/$edge_arch" \
      -o "$edge_docker_output,dest=$WORK/edge-image.tar" "$EDGE_CONTEXT"
    # shellcheck disable=SC2086
    GZIP= gzip $edge_gzip_flags "$WORK/edge-image.tar" > "$EDGE_SOURCE/$EDGE_NAME-linux-$edge_arch.tar.gz"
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

export DOCKER_BUILDKIT=1
if [ -z "${PICUS_VERIFY_RUN:-}" ]; then
  bash -eu -c '. tools/build-cache.sh; pull_base_images "$1"' sh "$EDGE_DOCKERFILE"
fi
printf '%s\n' "$EV" > "$EDGE_BINARIES/EDGE_VERSION"
set -- --build-arg VERSION="$V" --build-arg BUILD_COMMIT="$BUILD_COMMIT" --build-arg COMMIT_TIME="$COMMIT_TIME" \
  --build-context "edge-binaries=$EDGE_FILES" --build-arg EDGE_BASE_IMAGE="$EDGE_BASE_IMAGE"
[ -z "${GOPROXY:-}" ] || set -- "$@" --build-arg GOPROXY="$GOPROXY"
if [ -n "${PICUS_VERIFY_RUN:-}" ]; then
  docker buildx build --builder "$PICUS_VERIFY_RUN" --load --provenance=false \
    --label picus.verify=install --label "picus.verify.run=$PICUS_VERIFY_RUN" \
    -f "$EDGE_DOCKERFILE" --platform "linux/$ARCH" "$@" -t "picus/picus:$V" .
else
  docker build -f "$EDGE_DOCKERFILE" --platform "linux/$ARCH" "$@" -t "picus/picus:$V" .
fi
local_id=$(docker image inspect --format '{{.Id}}' "picus/picus:$V")
printf '%s\n' "$local_id" | grep -Eq '^sha256:[0-9a-f]{64}$'
# The platform hands these binaries to hosts; refuse a package whose image carries other ones.
set --
if [ -n "${PICUS_VERIFY_RUN:-}" ]; then
  set -- --name "$PICUS_VERIFY_RUN-image-check" --label picus.verify=install --label "picus.verify.run=$PICUS_VERIFY_RUN"
fi
image_box=$(docker create "$@" "picus/picus:$V")
for edge_arch in amd64 arm64; do
  shipped=$(docker cp "$image_box:/usr/local/share/picus/edge/picus-edge-linux-$edge_arch" - | tar -xOf - | sha256sum)
  built=$(sha256sum < "$EDGE_BINARIES/picus-edge-linux-$edge_arch")
  [ "${shipped%% *}" = "${built%% *}" ] || { echo "平台镜像里的 Edge $edge_arch 二进制与本次构建不符。" >&2; exit 1; }
done

OUT=$WORK/$NAME
mkdir -p "$OUT/images"
cp deploy/install.sh deploy/application.template.yaml deploy/compose.yaml deploy/compose.release.yaml deploy/compose.external-observability.yaml \
  deploy/compose.datadir.yaml "$OUT/"
cp LICENSE "$OUT/"
cp -R deploy/bin "$OUT/bin"
chmod 755 "$OUT/install.sh" "$OUT/bin/picus" "$OUT/bin/"*.sh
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
cp deploy/verify-images.sh "$OUT/images/verify.sh"
{ docker save "picus/picus:$V" || : > "$WORK/save.failed"; } | gzip -n > "$OUT/images/picus-$V.tar.gz"
[ ! -e "$WORK/save.failed" ] || { echo '保存平台镜像失败。' >&2; exit 1; }
# Bind the record to the same platform config that a classic daemon will
# load. A containerd-backed builder may identify its local image by the index.
image_id=$(tar -xzOf - manifest.json < "$OUT/images/picus-$V.tar.gz" |
  jq -er --arg image "picus/picus:$V" '
    if length == 1 and .[0].RepoTags == [$image] then
      .[0].Config | capture("^(?:blobs/sha256/(?<blob>[0-9a-f]{64})|(?<legacy>[0-9a-f]{64})[.]json)$")
      | "sha256:" + (.blob // .legacy)
    else error("expected one platform image") end')
sh tools/image-inputs.sh "$OUT" "$ARCH" "$V" "$local_id" "$image_id" > "$OUT/images/LOCK"
MSYS_NO_PATHCONV=1 docker cp "$image_box:/usr/local/share/picus/distribution" "$WORK/distribution"
if python3 -c 'import sys' >/dev/null 2>&1; then python_bin=python3; else python_bin=python; fi
"$python_bin" -B tools/distribution.py collect "$WORK/distribution" "$ARCH" "$OUT" "$EDGE_BASE_IMAGE"
checksums "$OUT"
tar -C "$WORK" -czf - "$NAME" > "$WORK/$NAME.tar.gz"

bundle_digest=""
if [ -n "$BUNDLE" ]; then
  sh "$OUT/install.sh" bundle --output "$WORK/$bundle"
  bundle_digest=$(file_digest "$WORK/$bundle")
fi

assert_release_versions
docker rm -v "$image_box" > /dev/null
image_box=""

archive_digest=$(file_digest "$WORK/$NAME.tar.gz")
printf '%s  %s\n' "${archive_digest#sha256:}" "$NAME.tar.gz" > "$WORK/$NAME.tar.gz.sha256"
jq -n --arg version "$V" --arg arch "$ARCH" --arg commit "$BUILD_COMMIT" --arg image_id "$image_id" \
  --arg archive_digest "$archive_digest" --arg manifest_digest "$(file_digest "$OUT/SHA256SUMS")" \
  --arg image_lock_digest "$(file_digest "$OUT/images/LOCK")" --arg bundle_digest "$bundle_digest" \
  '{version: $version, arch: $arch, commit: $commit, image_id: $image_id, archive_digest: $archive_digest,
    manifest_digest: $manifest_digest, image_lock_digest: $image_lock_digest, bundle_digest: $bundle_digest}' > "$WORK/platform.json"

if [ -n "$BUNDLE" ]; then publish_bundle; fi
if [ -n "$PUBLISH_EDGE" ]; then mv "$EDGE_SOURCE" "$EDGE_OUT"; fi
if [ -n "$FORCE_REBUILD" ]; then rm -rf "$PLATFORM_DIR"; fi
mv "$OUT" "$PLATFORM_DIR"
mv -f "$WORK/$NAME.tar.gz" "$PLATFORM_ARCHIVE"
mv -f "$WORK/$NAME.tar.gz.sha256" "$PLATFORM_ARCHIVE.sha256"
mv -f "$WORK/platform.json" "$PLATFORM_RECORD"
echo "发布包：$PLATFORM_ARCHIVE"
echo "Edge 发布目录：$EDGE_OUT"
if [ -n "$NEW_EDGE" ]; then
  mv -f "$WORK/release.json" "$RECORD"
  echo "已写入 Edge $EV 的发布记录：$RECORD"
fi

if [ -z "${PICUS_VERIFY_RUN:-}" ]; then
  docker image rm -f "picus/picus:$V" >/dev/null 2>&1 || true
  bash -c '. tools/build-cache.sh; trim_build_cache'
fi
