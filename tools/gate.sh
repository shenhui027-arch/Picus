#!/usr/bin/env bash
# The pre-merge gate: secret scan, server vet and tests (against a real PostgreSQL), console type check
# and build, dependency licenses, compose config, alert rule tests.
# Go runs in a container, so the host only needs Docker, Node and pnpm.
# Usage: tools/gate.sh | tools/gate.sh --integration <core|s2a|s2b> [go test -run pattern]
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2
if python3 -c 'import sys' >/dev/null 2>&1; then
  python_bin=python3
else
  python_bin=python
fi
if (( $# )); then
  if [[ $1 != --integration || $# -lt 2 || $# -gt 3 || ! $2 =~ ^(core|s2a|s2b)$ ]]; then
    echo "Usage: $0 | $0 --integration <core|s2a|s2b> [go test -run pattern]" >&2
    exit 2
  fi
  # A targeted run is separate from the merge gate. Never relabel an earlier or empty record.
  set -eo pipefail
  revision=$(git rev-parse HEAD)
  dirty=$(git status --porcelain -- server tools)
  mkdir -p dist
  report=$(mktemp "dist/skill-clients-$2.XXXXXXXX")
  suite=$2
  shift 2
  profile=$suite
  [[ $profile != core ]] || profile=
  ONLY=$profile PICUS_IT_REPORT="$ROOT/$report" bash tools/skill-clients-it.sh "$@"
  "$python_bin" -B tools/release_evidence.py "$report"
  after=$(git status --porcelain -- server tools)
  head=$(git rev-parse HEAD)
  if [[ -n $dirty || -n $after || $head != "$revision" ]]; then
    echo "仅供开发自测，源码有本地修改或运行中提交发生变化：$report"
  else
    printf '\n<!-- picus-it %s %s -->\n' "$revision" "$suite" >> "$report"
    echo "真实依赖记录（仅表中通过项）：$report"
  fi
  exit 0
fi
FAILS=0
# Each run logs to its own directory, so gates running side by side do not overwrite each other.
LOGS=$(mktemp -d "${TMPDIR:-/tmp}/picus-gate-logs.XXXXXX") || exit 2

step() {  # step <name> <command...>
  local name=$1; shift; local start; start=$(date +%s)
  if "$@" > "$LOGS/${name//\//_}.log" 2>&1; then
    if [ "$name" = quality ]; then cat "$LOGS/quality.log"; fi
    echo "PASS $name $(( $(date +%s) - start ))s"
  else
    echo "FAIL $name $(( $(date +%s) - start ))s"; tail -30 "$LOGS/${name//\//_}.log"; FAILS=$((FAILS + 1))
  fi
}

# Tests that need a database get a throwaway PostgreSQL on a private network; without the URL they skip.
GATE_NET=picus-gate-$$
GATE_PG=picus-gate-pg-$$
PROM_IMAGE=prom/prometheus:v3.5.0
PROM_BOX=""
TEST_DB_URL="postgres://picus:gate-only@$GATE_PG:5432/picus?sslmode=disable"
cleanup() {
  [ -z "$PROM_BOX" ] || docker rm -v "$PROM_BOX" >/dev/null 2>&1
  docker rm -fv "$GATE_PG" >/dev/null 2>&1
  docker network rm "$GATE_NET" >/dev/null 2>&1
}
trap cleanup EXIT
start_test_db() {
  local image
  image=$(sh tools/test-postgres-image.sh) || return 1
  docker network create "$GATE_NET" >/dev/null && docker run -d --name "$GATE_PG" --network "$GATE_NET" -e POSTGRES_USER=picus -e POSTGRES_PASSWORD=gate-only -e POSTGRES_DB=picus "$image" >/dev/null || return 1
  for _ in $(seq 1 60); do docker exec "$GATE_PG" pg_isready -U picus -d picus >/dev/null 2>&1 && return 0; sleep 1; done; return 1
}

go_in_docker() {
  local script=$1
  shift
  # The whole repository is mounted: the config tests read the shipped application.yaml files under deploy/.
  MSYS_NO_PATHCONV=1 docker run --rm --network "$GATE_NET" -e PICUS_TEST_DATABASE_URL="$TEST_DB_URL" -v "$ROOT:/repo" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
    -w /repo/server -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(tr -d '\r\n' < "$ROOT/server/build.tags")" "$@" golang:1.27-alpine sh -o pipefail -c "$script"
}

test_server() {
  local mount_dir=$LOGS
  PROM_BOX=$(docker create "$PROM_IMAGE") || return 1
  (set -o pipefail; MSYS_NO_PATHCONV=1 docker cp "$PROM_BOX:/bin/promtool" - | tar -xO > "$LOGS/promtool") || return 1
  chmod +x "$LOGS/promtool" || return 1
  if [[ $OSTYPE == msys ]]; then mount_dir=$(cd "$LOGS" && pwd -W) || return 1; fi
  go_in_docker 'promtool --version && apk add --no-cache acl >/dev/null && go test -p 1 ./...' \
    -v "$mount_dir/promtool:/usr/local/bin/promtool:ro" -e PICUS_REQUIRE_PROMTOOL=1
}

# Scans every commit reachable from HEAD, so run the gate after committing. The scan reads history,
# which lives in the primary checkout: a linked worktree's .git is only a pointer to it. The rules
# are this checkout's .gitleaks.toml and exact historical fixture fingerprints, even in a linked worktree.
REPO=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
step secrets env MSYS_NO_PATHCONV=1 docker run --rm -v "$REPO:/repo:ro" -v "$ROOT/.gitleaks.toml:/gitleaks.toml:ro" -v "$ROOT/.gitleaksignore:/.gitleaksignore:ro" -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory \
  -e 'GIT_CONFIG_VALUE_0=*' ghcr.io/gitleaks/gitleaks:v8.24.3 git --no-banner --config /gitleaks.toml --gitleaks-ignore-path /.gitleaksignore --redact --log-opts="$(git rev-parse HEAD)" /repo
# Two branches can each add a migration with the same version: git sees two files and no conflict,
# and goose then refuses to start. So the versions here are checked together with those on master.
check_migration_versions() {
  git fetch -q origin refs/heads/master:refs/remotes/origin/master || { echo "could not fetch origin/master"; return 1; }
  local upstream current dup
  upstream=$(git ls-tree --name-only origin/master server/internal/store/migrations/) ||
    { echo "could not read migrations on origin/master"; return 1; }
  current=$(ls -1 server/internal/store/migrations/) ||
    { echo "could not read local migrations"; return 1; }
  dup=$(set -o pipefail; printf '%s\n' "$current" "$upstream" | sed 's#.*/##' |
    sort -u | cut -d_ -f1 | sort | uniq -d) || return 1
  [ -z "$dup" ] || { echo "migration versions used by more than one file (here or on origin/master): $dup"; return 1; }
}
step server/migrations check_migration_versions
step server/test-db start_test_db
# Size limits apply to the whole tree. Smaller changes remain advisory.
# shellcheck source=tools/quality.sh
. tools/quality.sh
step quality quality_check go_in_docker 'cd /repo && go test tools/quality.go tools/quality_test.go </dev/null && go run tools/quality.go' -i
step server/fmt go_in_docker 'test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }'
step server/vet go_in_docker 'go vet ./...'
# One package at a time: they share the test database.
# acl: the Edge uninstall tests restore real ACLs with setfacl and getfacl.
step server/test test_server
step web/install bash -c 'cd web && pnpm install --frozen-lockfile --reporter=silent'
step web/test bash -c 'cd web && pnpm test'
step web/build bash -c 'cd web && pnpm build'

# What we ship must be releasable under MIT or Apache-2.0 (docs/开发约定.md §1): every third-party
# module compiled into the two binaries needs a license file that names none of the copyleft or
# source-available licenses, and every package in the console must be under an allowed one.
check_licenses() {
  # Nested modules without a license file of their own, each checked by hand against the license at
  # their repository's root: franz-go's kmsg and kadm are under its BSD-3-Clause LICENSE.
  go_in_docker 'go list -deps -f "{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}" ./cmd/picus ./cmd/picus-edge | sort -u | {
    bad=0
    while read -r mod dir; do
      files=$(find "$dir" -maxdepth 1 -type f \( -iname "licen[cs]e*" -o -iname "copying*" \))
      if [ -z "$files" ]; then
        case "$mod" in
          github.com/twmb/franz-go/pkg/kmsg|github.com/twmb/franz-go/pkg/kadm) continue ;;
        esac
        echo "$mod: no license file"; bad=1
      elif grep -qiE "Mozilla|GNU|Affero|Eclipse|Server Side|Business Source" $files; then echo "$mod: license not allowed"; bad=1; fi
    done
    exit $bad
  }' || return 1
  # A module under an allowed license can still carry files under another one (gotreesitter ships GPL
  # and MPL grammars): no Go file compiled into the binaries may declare a copyleft SPDX license.
  go_in_docker 'go list -deps -f "{{if .Module}}{{if not .Module.Main}}{{.Dir}} {{join .GoFiles \" \"}}{{end}}{{end}}" ./cmd/picus ./cmd/picus-edge | {
    bad=0
    while read -r dir files; do
      for f in $files; do
        if head -20 "$dir/$f" | grep -E "SPDX-License-Identifier:.*(GPL|MPL|EPL|SSPL|BUSL)" >/dev/null; then echo "$dir/$f: copyleft file compiled in"; bad=1; fi
      done
    done
    exit $bad
  }' || return 1
  (set -o pipefail; cd web && pnpm licenses list --prod --json | node -e '
    const allowed = new Set(["MIT", "ISC", "BSD-2-Clause", "BSD-3-Clause", "Apache-2.0", "0BSD"]);
    function selected(expression) {
      const alternatives = /^\(([A-Za-z0-9.-]+(?: OR [A-Za-z0-9.-]+)+)\)$/.exec(expression);
      return (alternatives ? alternatives[1].split(" OR ") : [expression])
        .find(id => allowed.has(id));
    }
    const bad = Object.entries(JSON.parse(require("fs").readFileSync(0, "utf8")))
      .flatMap(([license, packages]) => {
        const choice = selected(license);
        if (!choice) return packages.map(p => `${p.name}: ${license}`);
        if (choice !== license) {
          for (const p of packages) console.log(`${p.name}: ${license} -> ${choice}`);
        }
        return [];
      });
    if (bad.length) { console.log(bad.join("\n")); process.exit(1); }')
}
step deps/licenses check_licenses
# With the development stack's settings, and layered the way install.sh layers it (placeholder values):
# this only checks that the files are well formed.
check_lab_preview() {
  local config
  config=$(docker compose -f tools/lab-preview.compose.yaml --env-file tools/lab-preview.env --profile fixtures config --format json) || return 1
  node -e '
    const {services} = JSON.parse(require("node:fs").readFileSync(0, "utf8"));
    const rc = services.app.image.match(/-rc\.(\d+)$/)?.[1];
    for (const s of Object.values(services)) {
      if (s.restart !== "no" || !s.mem_limit || s.memswap_limit !== s.mem_limit || !s.cpus ||
          !s.logging?.options?.["max-size"] || !s.logging.options["max-file"]) {
        console.error("预览服务缺少资源限制、按需启动策略或日志轮转", s.container_name);
        process.exit(1);
      }
    }
    if (!rc || Object.values(services).some(s => !s.container_name?.startsWith("picus-rc" + rc + "-"))) {
      console.error("预览容器名称与平台镜像的 RC 版本不一致");
      process.exit(1);
    }
  ' <<< "$config"
}
step lab/preview check_lab_preview
step deploy/config docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env config -q
step deploy/config-release env POSTGRES_PASSWORD=x GRAFANA_ADMIN_PASSWORD=x IMAGE_TAG=0.0.0 DATA_ROOT=/x docker compose -f deploy/compose.yaml \
  -f deploy/compose.release.yaml -f deploy/compose.external-observability.yaml -f deploy/compose.datadir.yaml config -q

# These exercise the installer with a Docker double, not an installed release.
step deploy/upgrade-mock env MSYS_NO_PATHCONV=1 docker run --network none --rm -v "$ROOT:/repo:ro" -w /repo alpine:3.21 sh -ec 'sh tools/verify-upgrade-offline.sh && sh tools/test-image-inputs.sh'
step deploy/operations env MSYS_NO_PATHCONV=1 docker run --network none --rm -v "$ROOT:/repo:ro" -w /repo alpine:3.21 sh -ec 'sh tools/test_ops_cli.sh && sh tools/test_layout015.sh'
step deploy/native "$python_bin" -B tools/test_native_release.py
step release/arguments bash tools/test-release-arguments.sh
step release/identity "$python_bin" -B tools/test_verify_release.py

step deploy/rules env MSYS_NO_PATHCONV=1 docker run --rm -v "$ROOT/deploy/config/rules:/rules:ro" -w /rules/tests --entrypoint promtool "$PROM_IMAGE" test rules platform_test.yml host_test.yml service_test.yml middleware_test.yml datastores_test.yml trend_test.yml

# Catch image build failures. The final archives are checked separately after packaging.
# shellcheck source=tools/build-cache.sh
. tools/build-cache.sh
pull_base_images deploy/Dockerfile
step deploy/image env DOCKER_BUILDKIT=1 docker build -q -f deploy/Dockerfile -t picus-gate:latest .
# Exercise the inventory collector on the same bytes as the image gate. Final
# notice reconciliation additionally needs the release archives and reviewed ZIP.
check_distribution() (
  set -o pipefail
  local box arch
  box=$(docker create picus-gate:latest) || return 1
  trap 'docker rm -v "$box" >/dev/null' EXIT
  arch=$(docker image inspect -f '{{.Architecture}}' picus-gate:latest) || return 1
  MSYS_NO_PATHCONV=1 docker cp "$box:/usr/local/share/picus/distribution" - |
    tar -xf - -C "$LOGS" || return 1
  "$python_bin" -B tools/distribution.py collect "$LOGS/distribution" "$arch"
)
step deps/distribution check_distribution
# The image is only checked, so it goes; the build cache is trimmed to its cap and the base images stay
# (see tools/build-cache.sh), so the next gate rebuilds only what changed. A trim leaves alone what a
# build running at the same time is using.
docker image rm -f picus-gate:latest >/dev/null 2>&1 || true
trim_build_cache

echo "SKIP optional component fixtures (select --integration by change scope)"
echo "SKIP original release install/upgrade/rollback (requires final archives, use verify-install.sh --release)"
echo "gate: $FAILS failing step(s)"
if [ "$FAILS" -eq 0 ]; then rm -rf "$LOGS"; else echo "gate: step logs in $LOGS"; fi
exit $(( FAILS > 0 ))
