#!/usr/bin/env bash
# Prints the input digest of the Edge release. release.sh shares the resolved image references with the build.

# These arguments are shared by the release builds and the input digest.
edge_build_flags=(--build-arg SOURCE_DATE_EPOCH=0 --provenance=false --sbom=false)
edge_oci_platforms=linux/amd64,linux/arm64
edge_oci_output=type=oci,rewrite-timestamp=true
edge_docker_output=type=docker,rewrite-timestamp=true
edge_gzip_flags=(-n -c)
edge_image_name=picus/picus-edge

edge_image_ref() {
  local image manifest
  image=$(sed -n "s/^ARG $1=//p" "$EDGE_DOCKERFILE") || return 1
  if [ -z "$image" ]; then
    echo "找不到 $EDGE_DOCKERFILE 中的 $1 默认值。" >&2
    return 1
  fi
  manifest=$(docker buildx imagetools inspect --format '{{json .Manifest}}' "$image") || return 1
  jq -er --arg image "$image" '
    def sha256:
      if type == "string" and test("^sha256:[0-9a-f]{64}$") then .
      else error("invalid digest for " + $image) end;
    def linux_digest($arch):
      [.manifests[] | select(.platform.os == "linux" and .platform.architecture == $arch) | .digest]
      | if length == 1 then .[0] | sha256
        else error("expected one linux/" + $arch + " manifest for " + $image) end;
    [$image + "@" + (.digest | sha256), linux_digest("amd64"), linux_digest("arm64")] | join(" ")
  ' <<< "$manifest"
}

edge_base_images() {
  local go_image base_image
  go_image=$(edge_image_ref EDGE_GO_IMAGE) || return 1
  base_image=$(edge_image_ref EDGE_BASE_IMAGE) || return 1
  read -r EDGE_GO_IMAGE EDGE_GO_AMD64 EDGE_GO_ARM64 <<< "$go_image"
  read -r EDGE_BASE_IMAGE EDGE_BASE_AMD64 EDGE_BASE_ARM64 <<< "$base_image"
}

edge_inputs() (
  set -euo pipefail
  template=$(cat <<'EOF'
{{- $pkg := . -}}
{{- with .Module -}}
  {{- if .Main -}}
    {{- range $pkg.GoFiles}}{{printf "file\t%s/%s\n" $pkg.Dir .}}{{end -}}
    {{- range $pkg.EmbedFiles}}{{printf "file\t%s/%s\n" $pkg.Dir .}}{{end -}}
    {{- range $pkg.SFiles}}{{printf "file\t%s/%s\n" $pkg.Dir .}}{{end -}}
    {{- range $pkg.HFiles}}{{printf "file\t%s/%s\n" $pkg.Dir .}}{{end -}}
    {{- range $pkg.SysoFiles}}{{printf "file\t%s/%s\n" $pkg.Dir .}}{{end -}}
    {{- with $pkg.DefaultGODEBUG}}{{printf "godebug\t%s\n" .}}{{end -}}
  {{- else -}}
    {{- $module := . -}}
    {{- printf "module\t%s\t%s\n" .Path .Version -}}
    {{- with .Replace -}}
      {{- if .Version -}}
        {{- printf "replace\t%s\t%s\t%s@%s\n" .Path .Version $module.Path $module.Version -}}
      {{- else -}}
        {{- printf "local\t%s\n" $module.Path -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
EOF
  )
  dependencies=$(MSYS_NO_PATHCONV=1 docker run --rm -i -v "$EDGE_CONTEXT:/repo:ro" \
    -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
    -e "GOPROXY=${GOPROXY:-https://goproxy.cn,direct}" -e CGO_ENABLED=0 -e GOOS=linux \
    -e GOAMD64=v1 -e GOARM64=v8.0 -e GOWORK=off -e GOTOOLCHAIN=local "$EDGE_GO_IMAGE" \
    sh -eu -s -- "$template" <<'CONTAINER_SH'
      toolchain=$(go version)
      printf "%s\n" "${toolchain% *}"
      go list -m -f "go directive {{.GoVersion}}"
      ca=$(sha256sum < /etc/ssl/certs/ca-certificates.crt)
      printf "ca-certificates %s\n" "${ca%% *}"
      deps=$(mktemp)
      tab=$(printf "\t")
      for arch in amd64 arm64; do
        GOARCH=$arch go list -mod=readonly -buildvcs=false -pgo=off -trimpath -deps -f "$1" ./cmd/picus-edge > "$deps"
        while IFS="$tab" read -r kind path version original; do
          case $kind in
            file)
              path=${path#/repo/server/}
              hash=$(sha256sum < "$path")
              printf "%s file %s %s\n" "$arch" "${hash%% *}" "$path"
              ;;
            module) printf "%s module %s@%s\n" "$arch" "$path" "$version" ;;
            replace) printf "%s replace %s => %s@%s\n" "$arch" "$original" "$path" "$version" ;;
            godebug) printf "%s DefaultGODEBUG %s\n" "$arch" "$path" ;;
            local) echo "Edge 发布不支持本地 Go 模块替换：$path" >&2; exit 1 ;;
          esac
        done < "$deps"
        awk -F '\t' -v arch="$arch" '
          FILENAME != "go.sum" {
            if ($1 == "module" || $1 == "replace") used[$2 " " $3] = 1
            next
          }
          {
            split($0, fields, " ")
            sub(/\/go\.mod$/, "", fields[2])
            if (used[fields[1] " " fields[2]]) print arch " sum " $0
          }
        ' "$deps" go.sum
      done
CONTAINER_SH
  )

  recipe=$(sed -n '/^# BEGIN EDGE$/,/^# END EDGE$/p' "$EDGE_DOCKERFILE")
  [[ $recipe == '# BEGIN EDGE'*'# END EDGE' ]] || { echo "找不到 Dockerfile 的 Edge 段落。" >&2; exit 1; }
  recipe_hash=$(printf '%s\n' "$recipe" | sha256sum)
  # The index pins the build's resolution. Only the two supported platforms affect versioning.
  printf '%s\n' "$dependencies" "Dockerfile ${recipe_hash%% *}" \
    "go linux/amd64 $EDGE_GO_AMD64" "go linux/arm64 $EDGE_GO_ARM64" \
    "base linux/amd64 $EDGE_BASE_AMD64" "base linux/arm64 $EDGE_BASE_ARM64" \
    "build ${edge_build_flags[*]}" "oci $edge_oci_platforms $edge_oci_output" "docker $edge_docker_output" \
    "gzip ${edge_gzip_flags[*]}" "image $edge_image_name" |
    LC_ALL=C sort -u | sha256sum | awk '{ print "sha256:" $1 }'
)

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  set -euo pipefail
  ROOT=$(git rev-parse --show-toplevel)
  cd "$ROOT"
  EDGE_CONTEXT=$ROOT
  EDGE_DOCKERFILE=deploy/Dockerfile
  edge_base_images
  edge_inputs
fi
