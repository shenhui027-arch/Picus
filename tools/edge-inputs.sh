#!/usr/bin/env bash
# Prints the input digest of the Edge release. release.sh shares the resolved image references with the build.

edge_image_ref() {
  local digest
  digest=$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$1") || return 1
  if [[ ! $digest =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "无法解析 $1 的镜像摘要：$digest" >&2
    return 1
  fi
  printf '%s@%s\n' "$1" "$digest"
}

edge_base_images() {
  EDGE_GO_IMAGE=$(edge_image_ref golang:1.24-alpine) || return 1
  EDGE_BASE_IMAGE=$(edge_image_ref alpine:3.21)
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
  dependencies=$(MSYS_NO_PATHCONV=1 docker run --rm -i -v "$ROOT:/repo:ro" \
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
        GOARCH=$arch go list -mod=readonly -buildvcs=false -trimpath -deps -f "$1" ./cmd/picus-edge > "$deps"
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

  recipe=$(sed -n '/^# BEGIN EDGE$/,/^# END EDGE$/p' deploy/Dockerfile)
  [[ $recipe == '# BEGIN EDGE'*'# END EDGE' ]] || { echo "找不到 Dockerfile 的 Edge 段落。" >&2; exit 1; }
  recipe_hash=$(printf '%s\n' "$recipe" | sha256sum)
  printf '%s\n' "$dependencies" "$EDGE_GO_IMAGE" "$EDGE_BASE_IMAGE" "Dockerfile ${recipe_hash%% *}" |
    LC_ALL=C sort -u | sha256sum | awk '{ print "sha256:" $1 }'
)

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  set -euo pipefail
  ROOT=$(git rev-parse --show-toplevel)
  cd "$ROOT"
  edge_base_images
  edge_inputs
fi
