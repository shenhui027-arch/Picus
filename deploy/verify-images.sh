#!/bin/sh
# Sourced by the verified release installer. The Docker archive is separate from
# the platform release. Its tags alone are not evidence of the selected images.
verify_image_inputs() {
  IMAGE_LOCK=${1:-$PKG/images/LOCK}
  IMAGE_PLATFORM=linux/$(arch)
  IMAGE_SCOPE=full
  case $IMAGE_PLATFORM in linux/amd64 | linux/arm64) ;; *) die "不支持的镜像架构：$IMAGE_PLATFORM。" ;; esac
  # The release compose file adds Picus. All third-party images are declared
  # by compose.yaml, including the optional observation stack.
  awk -v platform="$IMAGE_PLATFORM" -v picus="picus/picus:$VERSION" '
    function digest(v) {return length(v) == 71 && v ~ /^sha256:[0-9a-f]+$/}
    NR == FNR {
      if ($1 == "image:" && index($2, "${IMAGE_REGISTRY:-}") == 1)
        required[substr($2, length("${IMAGE_REGISTRY:-}") + 1)] = 1
      next
    }
    NF != 5 || $1 != platform || ($2 != "core" && $2 != "obs") || !digest($4) || seen[$3]++ {exit 1}
    $3 == picus {if ($5 != "package" || $2 != "core") exit 1; next}
    {
      if (!($3 in required)) exit 1
      repo = $3; sub(/:[^:]+$/, "", repo)
      if (!index(repo, "/")) repo = "library/" repo
      if (split($5, src, "@") != 2 || src[1] != "docker.io/" repo || !digest(src[2])) exit 1
      if ($2 == "core") core++
    }
    END {
      if (!seen[picus] || !core) exit 1
      for (name in required) if (!seen[name]) exit 1
    }' "$PKG/compose.yaml" "$IMAGE_LOCK" ||
    die "镜像清单缺项、重复，或来源、摘要、架构与 Picus $VERSION ($IMAGE_PLATFORM) 不符。"
  if [ -n "$NO_OBS" ]; then IMAGE_SCOPE=core; fi
  if [ "$CMD" != bundle ] && [ -f "$ENVF" ]; then
    case $(env_get COMPOSE_FILE) in *external-observability*) IMAGE_SCOPE=core ;; esac
  elif [ "$CMD" = install ] && [ -f "$DIR/application.yaml" ]; then
    # A placed configuration is rendered later, before checking the actual service set.
    IMAGE_SCOPE=core
  fi
  case $CMD in
    upgrade | upgrade-check)
      [ "$(env_get IMAGE_TAG)" = "$from" ] ||
        die "已安装版本与 .compose.env 的平台镜像版本不一致，无法确认升级基线。"
      ;;
  esac
  IMAGE_LOCKED=1
  [ -n "$BUNDLE" ] || return 0
  checksum=$(sha256sum < "$BUNDLE") || die "无法读取离线镜像包 $BUNDLE。"
  [ -s "$BUNDLE.sha256" ] && [ ! -L "$BUNDLE.sha256" ] &&
    awk -v name="$(basename "$BUNDLE")" -v sha="${checksum%% *}" '
      NR != 1 || "sha256:" $1 != "sha256:" sha || substr($0, 65, 2) !~ /^ [ *]$/ || substr($0, 67) != name {exit 1}
      END {if (NR != 1) exit 1}' "$BUNDLE.sha256" ||
    die "离线镜像包需要匹配的校验文件 $BUNDLE.sha256。"
  verify_saved_bundle "$BUNDLE"
}

# Check the manifest and the presence of every referenced config and layer
# without Docker or extracting files. Docker verifies the loaded content below.
verify_saved_bundle() {
  z=
  if [ "$(od -An -tx1 -N2 "$1" | tr -d '[:space:]')" = 1f8b ]; then z=z; fi
  manifest=$(tar "-xO${z}f" - manifest.json < "$1") || die "无法读取离线镜像包的 manifest.json。"
  members=$(tar "-t${z}f" - < "$1") || die "无法读取离线镜像包的文件清单。"
  # Both classic and OCI docker save archives contain manifest.json. Only
  # Config, RepoTags and Layers at the top level of each image are relevant.
  IMAGE_BUNDLE_SCOPE=$({
    printf '%s\n' "$manifest" | tr -d '[:space:]'
    printf '\n%s\n' "$members"
  } | awk -v scope="$IMAGE_SCOPE" '
    NR == FNR {ids[$3]=substr($4, 8); groups[$3]=$2; next}
    FNR == 1 {
      if ($0 !~ /^\[\{.*\}\]$/) exit 1
      count = split($0, entries, /\},\{/)
      for (i = 1; i <= count; i++) {
        row = entries[i]
        if (!match(row, /"Config":"[^"]+"/)) exit 1
        config = substr(row, RSTART + 10, RLENGTH - 11)
        needed[config] = 1
        if (!match(row, /"RepoTags":\["[^]]+"\]/)) exit 1
        n = split(substr(row, RSTART + 13, RLENGTH - 15), tags, /","/)
        for (j = 1; j <= n; j++) {
          name = tags[j]
          if (!(name in ids) || seen[name]++ ||
              (config != ids[name] ".json" && config != "blobs/sha256/" ids[name])) exit 1
          if (groups[name] == "obs") has_obs = 1
        }
        if (!match(row, /"Layers":\["[^]]+"\]/)) exit 1
        n = split(substr(row, RSTART + 11, RLENGTH - 13), layers, /","/)
        for (j = 1; j <= n; j++) needed[layers[j]] = 1
      }
      next
    }
    {files[$0]++}
    END {
      if (files["manifest.json"] != 1) exit 1
      for (path in needed) if (files[path] != 1) exit 1
      for (name in ids)
        if (!seen[name] && (groups[name] == "core" || scope == "full" || has_obs)) exit 1
      print has_obs ? "full" : "core"
    }' "$IMAGE_LOCK" -) || die "离线镜像包缺项，或镜像身份与 Picus $VERSION ($IMAGE_PLATFORM) 不符。"
  unset manifest members
}

# The lock identifies an image by its platform config. Classic Docker reports
# that digest as .Id. A containerd store can return an index or manifest ID
# instead. Resolve the immutable engine ID, never re-read a mutable tag.
matches_locked_config() (
  [ "$1" != "$2" ] || exit 0
  # Older engines cannot select a platform on export. Only accept their
  # default export when it contains one unambiguous configuration.
  manifest=$(docker image save --platform "$IMAGE_PLATFORM" "$1" 2>/dev/null |
    tar -xOf - manifest.json 2>/dev/null) ||
    manifest=$(docker image save "$1" 2>/dev/null | tar -xOf - manifest.json 2>/dev/null) || exit 1
  # Docker emits exactly one config for the requested platform. Reject an
  # ambiguous export and never extract its layers into the filesystem.
  printf '%s\n' "$manifest" | tr -d '[:space:]' | awk -v digest="${2#sha256:}" '
    {
      if (split($0, fields, /"Config":"/) != 2) exit 1
      split(fields[2], config, /"/)
      if (config[1] != "blobs/sha256/" digest && config[1] != digest ".json") exit 1
    }
    END {if (NR != 1) exit 1}'
)

verify_platform_id() {
  matches_locked_config "$1" "$(awk '$5 == "package" {print $4}' "$IMAGE_LOCK")" ||
    die "平台镜像 ID 与 Picus $VERSION ($IMAGE_PLATFORM) 的发布记录不符。"
}

image_matches() {
  actual=$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$1" 2>/dev/null) &&
    [ "${actual% *}" = "$IMAGE_PLATFORM" ] &&
    matches_locked_config "${actual#* }" "$2"
}

prepare_image_set() (
  registry=$1
  for target in $2; do
    image=${target#"$registry"}
    row=$(awk -v image="$image" '$3 == image {print $4, $5}' "$IMAGE_LOCK")
    [ -n "$row" ] || die "镜像清单缺少 $target。"
    id=${row%% *} source=${row#* }
    if [ "$source" = package ]; then
      image_matches "$target" "$id" || die "平台镜像 $target 与发布记录不符。"
      continue
    fi
    if [ -n "$BUNDLE" ]; then
      # Never silently fill a hole in a supplied archive from the cache or network.
      image_matches "$image" "$id" || die "离线镜像 $image 与清单中的架构或 ID 不符。"
      [ "$image" != "$target" ] || continue
    elif image_matches "$target" "$id"; then
      continue
    elif ! image_matches "$id" "$id"; then
      # A mirror may re-encode the manifest. Its config ID must still match.
      [ -z "$registry" ] || source=$target
      docker pull --platform "$IMAGE_PLATFORM" "$source" || die "无法获取 $target，请提供对应版本的完整离线镜像包。"
      image_matches "$source" "$id" || die "镜像 $source 与发布清单中的架构或 ID 不符。"
      [ "$source" != "$target" ] || continue
    fi
    # Only the ID of the verified local object can be tagged on both stores.
    local_id=${actual#* }
    docker tag "$local_id" "$target"
    image_matches "$target" "$local_id" || die "无法将 $target 指向发布清单中的镜像。"
  done
)

prepare_locked_images() {
  case $(env_get COMPOSE_FILE) in
    *external-observability*) scope=core ;;
    *) scope=full ;;
  esac
  if [ -n "$BUNDLE" ] && [ "$IMAGE_BUNDLE_SCOPE" = core ] && [ "$scope" = full ]; then
    die "当前配置启用了自带观测栈，请提供完整离线镜像包。"
  fi
  images=$(compose_in "$PKG" config --images) || die "无法解析 compose 配置。"
  registry=$(env_get IMAGE_REGISTRY)
  printf '%s\n' "$images" | awk -v reg="$registry" -v scope="$scope" '
    NR == FNR {if ($2 == "core" || scope == "full") wanted[reg $3]=1; next}
    {seen[$0]=1}
    END {for (image in wanted) if (!seen[image]) exit 1}' "$IMAGE_LOCK" - ||
    die "实际 compose 配置缺少发布清单要求的镜像。"
  prepare_image_set "$registry" "$images"
}

prepare_locked_bundle() (
  platform_image ""
  prepare_image_set "" "$1"
)

# Capture what this Compose project actually ran before docker load/pull can
# move a tag. Include stopped setup containers and collapse shared references.
site_dependency_images() (
  set -f
  platform=$(env_get IMAGE_REGISTRY)picus/picus:$(env_get IMAGE_TAG)
  refs=$(dc config --images) || exit 1
  ids=$(dc ps -aq) && [ -n "$ids" ] || exit 1
  # shellcheck disable=SC2086
  containers=$(docker inspect -f '{{.Config.Image}} {{.Image}}' $ids) || exit 1
  pairs=$(printf '%s\n' "$containers" | awk -v refs="$refs" -v platform="$platform" '
    BEGIN {
      n=split(refs, images, /[[:space:]]+/)
      for (i=1; i<=n; i++) if (images[i] != platform) wanted[images[i]]=1
    }
    $1 in wanted {
      if (NF != 2 || $2 !~ /^sha256:[0-9a-f]+$/ || length($2) != 71 ||
          ($1 in seen && seen[$1] != $2)) exit 1
      seen[$1]=$2
    }
    END {
      for (name in wanted) {
        if (!(name in seen)) exit 1
        print name, seen[name]
      }
    }') && [ -n "$pairs" ] || exit 1
  pairs=$(printf '%s\n' "$pairs" | LC_ALL=C sort) || exit 1
  if [ "${1:-}" != before ]; then printf '%s\n' "$pairs"; exit 0; fi
  # A tag can already differ from the running container. On an aborted
  # upgrade, leave the image store as it was before this attempt.
  while read -r ref old; do
    image_matches "$old" "$old" || die "无法确认升级前实际运行的依赖镜像 $ref ($old)。"
    prior=$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$ref") || exit 1
    printf '%s %s %s\n' "$ref" "$old" "${prior#* }"
  done <<EOF
$pairs
EOF
)

# Only the old image and the image selected by this upgrade may own the name.
# An independently moved tag is not ours to overwrite.
dependency_tag_id() {
  actual=$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$1") ||
    die "无法确认依赖镜像标签 $1。"
  case $actual in
    "$IMAGE_PLATFORM $2" | "$IMAGE_PLATFORM $3") printf '%s\n' "${actual#* }" ;;
    *)
      # Only the initial snapshot compares against the release config. Once
      # recorded, both sides of a rollback must be exact local identities.
      [ "${4:-}" = locked ] && [ "${actual% *}" = "$IMAGE_PLATFORM" ] &&
        matches_locked_config "${actual#* }" "$3" ||
        die "依赖镜像标签 $1 已指向其他镜像，未覆盖该标签。"
      printf '%s\n' "${actual#* }" ;;
  esac
}

# This file is part of the upgrade backup and covered by BACKUP.sha256.
save_dependency_images() (
  umask 077
  set -C
  registry=$(env_get IMAGE_REGISTRY)
  while read -r ref old prior; do
    target=$(awk -v name="${ref#"$registry"}" '$3 == name {print $4}' "$IMAGE_LOCK")
    after=$(dependency_tag_id "$ref" "$old" "$target" locked) || exit 1
    printf '%s %s %s\n' "$ref" "$old" "$after"
  done > "$1/DEPENDENCY_IMAGES" <<EOF
$2
EOF
  check_dependency_images "$1" "$DIR"
)

# Before a new rollback point is committed, revert only tags moved to this
# release. Never overwrite a subsequent change by a different operator.
restore_failed_dependencies() (
  registry=$(env_get IMAGE_REGISTRY "$DIR/.compose.env")
  failed=0
  while read -r ref old prior; do
    target=$(awk -v name="${ref#"$registry"}" '$3 == name {print $4}' "$IMAGE_LOCK")
    [ -n "$target" ] && [ "$prior" != "$target" ] || continue
    actual=$(docker image inspect -f '{{.Os}}/{{.Architecture}} {{.Id}}' "$ref") || { failed=1; continue; }
    [ "${actual#* }" != "$prior" ] || continue
    [ "${actual% *}" = "$IMAGE_PLATFORM" ] && matches_locked_config "${actual#* }" "$target" &&
      docker tag "$prior" "$ref" || failed=1
  done <<EOF
$1
EOF
  exit "$failed"
)

# Rollback preflight stays read-only, including for a previous release which
# had no image lock. Never run a script or Compose command from the snapshot.
check_dependency_images() (
  file=$1/DEPENDENCY_IMAGES
  registry=$(env_get IMAGE_REGISTRY "$2/.compose.env")
  IMAGE_PLATFORM=linux/$(arch)
  case $(env_get COMPOSE_FILE "$2/.compose.env") in *external-observability*) scope=core ;; *) scope=full ;; esac
  [ -f "$file" ] && [ ! -L "$file" ] && [ -s "$file" ] &&
    awk -v reg="$registry" -v scope="$scope" '
      function id(value) {return length(value) == 71 && value ~ /^sha256:[0-9a-f]+$/}
      NR == FNR {
        if ($1 == "image:" && index($2, "${IMAGE_REGISTRY:-}") == 1)
          allowed[reg substr($2, length("${IMAGE_REGISTRY:-}") + 1)]=1
        next
      }
      NF != 3 || !($1 in allowed) || seen[$1]++ || !id($2) || !id($3) {exit 1}
      {count++}
      END {
        if (!count) exit 1
        if (scope == "full") for (name in allowed) if (!seen[name]) exit 1
      }' "$2/compose.yaml" "$file" ||
    die "升级备份中的依赖镜像记录缺失或与原站点不符。"
  while read -r ref old after; do
    if [ -f "$2/lib/images/LOCK" ]; then
      previous=$(awk -v name="${ref#"$registry"}" -v p="$IMAGE_PLATFORM" '
        $1 == p && $3 == name {print $4}' "$2/lib/images/LOCK")
      [ -n "$previous" ] && matches_locked_config "$old" "$previous" ||
        die "升级前运行的 $ref 与原版镜像清单不符。"
    fi
    image_matches "$old" "$old" || die "升级前的依赖镜像 $ref ($old) 已不在本机或架构不符。"
    dependency_tag_id "$ref" "$old" "$after" >/dev/null || exit 1
  done < "$file"
)

restore_dependency_images() (
  IMAGE_PLATFORM=linux/$(arch)
  while read -r ref old after; do
    current=$(dependency_tag_id "$ref" "$old" "$after") || exit 1
    [ "$current" != "$old" ] || continue
    docker tag "$old" "$ref" && image_matches "$ref" "$old" ||
      die "无法将依赖镜像 $ref 恢复为 $old。"
  done < "$1/DEPENDENCY_IMAGES"
)

verify_dependency_images() (
  actual=$(site_dependency_images) || die "回退后未能读取原站点的全部依赖镜像。"
  expected=$(cut -d ' ' -f 1,2 "$1/DEPENDENCY_IMAGES") || exit 1
  [ "$actual" = "$expected" ] || die "回退后容器实际使用的依赖镜像与升级前不一致。"
)
