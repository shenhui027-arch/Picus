#!/bin/sh
# Exercise the platform record with no Docker daemon or registry.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' 0
mkdir "$work/bin" "$work/dist" "$work/source" "$work/source/dist"
# Match release.sh on Git Bash, where GNU tar interprets a drive prefix as a remote host.
PICUS_EDGE_DIST=$(cd "$work/dist" && { pwd -W 2>/dev/null || pwd -P; })
export PICUS_EDGE_DIST
export TEST_REPO=$work/source TEST_COMMIT=commit-a TEST_ARCH=amd64 TEST_CALLS=$work/calls
mkdir "$TEST_REPO/tools"
printf '%s\n' '9.8.7' > "$TEST_REPO/tools/release-version"
cat > "$work/bin/git" <<'SH'
#!/bin/sh
case $* in
  'rev-parse --show-toplevel') printf '%s\n' "$TEST_REPO" ;;
  'tag --list v'*) printf '%s\n' "${TEST_TAG:-}" ;;
  'rev-parse HEAD') printf '%s\n' "$TEST_COMMIT" ;;
  "show $TEST_COMMIT:tools/release-version") printf '%s\n' '9.8.7' ;;
  'log -1 --date=format-local:%Y-%m-%dT%H:%M:%SZ --format=%cd '*)
    [ "${TZ:-}" = UTC ] || exit 20
    printf '%s\n' '2026-12-03T12:00:00Z' ;;
  'status --porcelain=v1 --untracked-files=all') ;;
  'archive '*) printf '%s\n' 'archive' >> "$TEST_CALLS"; exit 17 ;;
  *) exit 18 ;;
esac
SH
cat > "$work/bin/docker" <<'SH'
#!/bin/sh
case $* in
  'info --format {{.Architecture}}') printf '%s\n' "$TEST_ARCH" ;;
  *) printf '%s\n' "$*" >> "$TEST_CALLS"; exit 19 ;;
esac
SH
chmod +x "$work/bin/git" "$work/bin/docker"
export PATH="$work/bin:$PATH"
version=9.8.7-rc.1
archive=$PICUS_EDGE_DIST/picus-$version-linux-amd64.tar.gz
platform=${archive%.tar.gz}
record=$platform.release.json
mkdir -p "$platform/edge" "$platform/images"
printf '%s\n' 'locked image fixture' > "$platform/images/LOCK"
edge_tar=picus-edge-$version-oci.tar
printf '%s\n' 'edge OCI fixture' > "$platform/edge/$edge_tar"
printf '%s\n' "$version" > "$platform/VERSION"
cat > "$platform/install.sh" <<'SH'
#!/bin/sh
set -eu
[ "$1" = bundle ] && [ "$2" = --output ]
package=$(dirname "$0")
edge=picus-edge-$(cat "$package/VERSION")-oci.tar
printf '%s\n' 'offline image fixture' > "$3"
cp "$package/edge/$edge" "$(dirname "$3")/$edge"
cd "$(dirname "$3")"
bundle=$(basename "$3")
sha256sum "$bundle" > "$bundle.sha256"
sha256sum "$edge" > "$edge.sha256"
SH
(cd "$platform" && sha256sum VERSION install.sh images/LOCK "edge/$edge_tar" > SHA256SUMS)
tar -C "$PICUS_EDGE_DIST" -czf - "${platform##*/}" > "$archive"
digest() {
  sum=$(sha256sum < "$1")
  printf 'sha256:%s\n' "${sum%% *}"
}
jq -n --arg version "$version" --arg commit "$TEST_COMMIT" --arg arch "$TEST_ARCH" \
  --arg image_id "$(digest "$platform/VERSION")" --arg archive_digest "$(digest "$archive")" \
  --arg manifest_digest "$(digest "$platform/SHA256SUMS")" --arg image_lock_digest "$(digest "$platform/images/LOCK")" \
  '{version: $version, arch: $arch, commit: $commit, image_id: $image_id,
    archive_digest: $archive_digest, manifest_digest: $manifest_digest, image_lock_digest: $image_lock_digest}' > "$record"
original=$(digest "$archive")

run_release() { sh "$repo/tools/release.sh" "$version" "$@" > "$work/out" 2>&1; }
fail() { cat "$work/out" >&2; printf '%s\n' "$*" >&2; exit 1; }

# Preview identity is checked before any daemon access, even with the overrides.
for invalid in 9.8.8-0.local.1 9.8.6-rc.1 9.8.7-rc.01 9.8.7-00.local.1 9.8.7; do
  if version=$invalid run_release --allow-dirty --force-rebuild; then fail "误接受预览版本 $invalid"; fi
  grep -Eq '目标版本|正式版本号|版本号 .* 无效' "$work/out" || fail "未在出包前拦截 $invalid"
done
if version=9.8.8-0.local.1 run_release --force-rebuild; then fail '固定提交不能借用下个版本号'; fi
grep -Fq '目标版本' "$work/out" || fail '未检查固定提交的目标版本'
[ ! -e "$TEST_CALLS" ] || fail 'invalid version reached the build'

mkdir "$TEST_REPO/dist/.release.lock"
if PICUS_EDGE_DIST=$work/other run_release; then fail 'a second output directory must respect the checkout lock'; fi
grep -Fq '无法取得发布锁' "$work/out" || fail 'lock contention was not reported'
rmdir "$TEST_REPO/dist/.release.lock"

run_release || fail 'same commit should reuse a verified release'
grep -Fq '复用已验证的平台发布包' "$work/out" || fail 'reuse was not reported'
printf '%s  wrong.tar.gz\n' "${original#sha256:}" > "$archive.sha256"
if run_release; then fail 'a mismatched platform checksum file must block reuse'; fi
grep -Fq 'wrong.tar.gz' "$archive.sha256" || fail 'reuse replaced a conflicting checksum file'
printf '%s  %s\n' "${original#sha256:}" "${archive##*/}" > "$archive.sha256"
run_release --bundle || fail 'a verified release should allow generating its first bundle'
run_release --bundle || fail 'a verified bundle should be reused'
grep -Fq '复用离线镜像包' "$work/out" || fail 'bundle reuse was not reported'
if TEST_COMMIT=commit-b run_release; then fail 'same version must reject another commit'; fi
grep -Fq '源码提交' "$work/out" || fail 'commit mismatch was not reported'
[ "$(digest "$archive")" = "$original" ] || fail 'refusal changed the released archive'

printf '%s\n' 'unrecorded file' > "$platform/untracked"
if run_release; then fail 'same commit must reject a changed unpacked directory'; fi
grep -Fq '目录缺失或内容' "$work/out" || fail 'directory mismatch was not reported'
rm "$platform/untracked"

cp "$archive" "$work/original.tar.gz"
printf '%s\n' 'corruption' >> "$archive"
if run_release; then fail 'same commit must reject a changed archive'; fi
grep -Fq '平台包缺失或摘要' "$work/out" || fail 'archive mismatch was not reported'
cp "$work/original.tar.gz" "$archive"

mv "$record" "$work/record"
if run_release; then fail 'legacy release without a record must not be replaced'; fi
grep -Fq '旧产物缺少平台发布记录' "$work/out" || fail 'legacy release refusal was not reported'
mv "$work/record" "$record"
[ ! -e "$TEST_CALLS" ] || fail 'reuse or refusal reached the build'

if TEST_TAG="v$version" run_release --force-rebuild; then fail 'forced rebuild reused a published version'; fi
grep -Fq "标签 v$version 已存在" "$work/out" || fail 'tag conflict was not reported'
[ ! -e "$TEST_CALLS" ] || fail 'tag conflict reached the build'
if run_release --force-rebuild; then fail 'the mock build must fail'; fi
if TEST_ARCH=arm64 run_release; then fail 'the mock build must fail'; fi
[ "$(grep -c '^archive$' "$TEST_CALLS")" -eq 2 ] || fail 'force and the other architecture should reach the build'
[ "$(digest "$archive")" = "$original" ] || fail 'a failed build changed the released archive'
printf '%s\n' '通过：同版本复用、拒绝覆盖、预发布版、架构隔离及强制重建入口'

# Resolve indexes and single-architecture manifests without touching a registry or local tags.
export TEST_PLATFORM_ID="$(digest "$platform/VERSION")" TEST_AMD="$(digest "$platform/images/LOCK")"
export TEST_ARM="$(digest "$platform/edge/$edge_tar")" TEST_CONFIG="$(digest "$platform/SHA256SUMS")"
cat > "$work/bin/docker" <<'SH'
#!/bin/sh
set -eu
case "$1 $2" in
  'compose -f')
    printf '%s\n' "picus/picus:$IMAGE_TAG" pgvector/pgvector:pg17 "picus/picus:$IMAGE_TAG"
    case $* in *external-observability*) ;; *) echo alpine:3.21 ;; esac ;;
  'image inspect')
    case $5 in picus/picus:*) printf 'linux/%s %s\n' "$TEST_ARCH" "$TEST_PLATFORM_ID" ;; *) exit 1 ;; esac ;;
  'buildx imagetools')
    case "$4 $5" in
      '--format {{json .Manifest}}')
        case $6 in
          pgvector/pgvector:pg17)
            printf '{"manifests":[{"digest":"%s","platform":{"os":"linux","architecture":"amd64"}},{"digest":"%s","platform":{"os":"linux","architecture":"arm64"}}]}\n' "$TEST_AMD" "$TEST_ARM" ;;
          alpine:3.21) printf '{"digest":"%s"}\n' "$TEST_AMD" ;;
          *) exit 1 ;;
        esac ;;
      '--format {{json .Image}}') printf '{"os":"%s","architecture":"%s"}\n' "${TEST_OS:-linux}" "$TEST_ARCH" ;;
      '--raw docker.io/'*'@sha256:'*) printf '{"config":{"digest":"%s"}}\n' "$TEST_CONFIG" ;;
      *) exit 1 ;;
    esac ;;
  *) exit 1 ;;
esac
SH
TEST_PLATFORM_CONFIG=$(digest "$archive")
for arch in amd64 arm64; do
  TEST_ARCH=$arch sh "$repo/tools/image-inputs.sh" "$platform" "$arch" "$version" "$TEST_PLATFORM_ID" "$TEST_PLATFORM_CONFIG" > "$work/inputs"
  selected=$TEST_AMD
  [ "$arch" != arm64 ] || selected=$TEST_ARM
  [ "$(wc -l < "$work/inputs")" -eq 3 ] || fail '镜像清单未去重'
  grep -Fxq "linux/$arch core picus/picus:$version $TEST_PLATFORM_CONFIG package" "$work/inputs" ||
    fail '平台镜像清单没有区分本地 ID 和离线包配置摘要'
  grep -Fxq "linux/$arch core pgvector/pgvector:pg17 $TEST_CONFIG docker.io/pgvector/pgvector@$selected" "$work/inputs" ||
    fail '镜像清单没有使用对应平台的来源和配置摘要'
  grep -Fxq "linux/$arch obs alpine:3.21 $TEST_CONFIG docker.io/library/alpine@$TEST_AMD" "$work/inputs" ||
    fail '单架构镜像来源不匹配'
done
if TEST_OS=windows sh "$repo/tools/image-inputs.sh" "$platform" amd64 "$version" "$TEST_PLATFORM_ID" "$TEST_PLATFORM_CONFIG" > "$work/inputs"; then
  fail '单架构镜像未检查操作系统'
fi
printf '%s\n' '通过：按架构解析第三方来源和镜像 ID，拒绝非 Linux 配置'
