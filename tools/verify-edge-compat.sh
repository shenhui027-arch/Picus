#!/usr/bin/env bash
# Verify that the preceding official Edge release connects to a new platform release.
# If there is no preceding release yet, supply the current Edge binary for a self-check.
# Usage: bash tools/verify-edge-compat.sh <linux-amd64-edge> [<platform-image>]
# Requires Docker Compose, curl, jq and GNU date. The supplied image is used as-is;
# without it, build the platform from this checkout.
set -euo pipefail
umask 077

if [[ $# -lt 1 || $# -gt 2 || ! -f ${1:-} ]]; then
  echo "用法：bash tools/verify-edge-compat.sh <linux-amd64 Edge 二进制> [<新平台镜像>]" >&2
  echo "传入上一正式版的 Edge；尚无上一版时可传入当前版自测。" >&2
  exit 2
fi
for tool in docker curl jq; do
  command -v "$tool" >/dev/null || { echo "找不到 $tool" >&2; exit 2; }
done

binary=$1
image=${2:-}
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
workdir=$(mktemp -d "${TMPDIR:-/tmp}/picus-edge-compat.XXXXXXXX")
suffix=${workdir##*.}
project=picus-edge-compat-${suffix,,}
run_label=com.picus.edge-compat.run
dev_env=$root/deploy/config/dev/compose.env
compose=(docker compose -p "$project" --env-file "$dev_env" -f "$workdir/compose.json")
cookies=$workdir/cookies
edge=
device_id=

cleanup() {
  local result=$? failed=0 containers built_image remaining
  local filter="label=$run_label=$project"
  local project_filter="label=com.docker.compose.project=$project"
  local -a ids
  trap '' INT TERM

  if containers=$(docker ps -aq --filter "$filter"); then
    if [[ -n $containers ]]; then
      mapfile -t ids <<< "$containers"
      docker rm -fv "${ids[@]}" >/dev/null || failed=1
    fi
  else
    failed=1
  fi
  if [[ -s $workdir/compose.json ]]; then
    "${compose[@]}" down -v >/dev/null || failed=1
    if [[ -z $image ]]; then
      if built_image=$(docker image ls -q "$project-picus"); then
        [[ -z $built_image ]] || docker image rm "$project-picus" >/dev/null || failed=1
      else
        failed=1
      fi
    fi
  fi
  rm -f -- "$cookies" || failed=1
  if ! remaining=$(
    docker ps -aq --filter "$filter" &&
      docker ps -aq --filter "$project_filter" &&
      docker network ls -q --filter "$project_filter" &&
      docker volume ls -q --filter "$project_filter"
  ) || [[ -n $remaining ]]; then
    failed=1
  fi
  if (( ! failed )) && rm -rf -- "$workdir"; then
    exit "$result"
  fi

  {
    printf '清理验收资源失败，Compose 项目为 %s，工作目录为 %s。可在 Bash 中重试：\n' "$project" "$workdir"
    printf '  ids=$(docker ps -aq --filter %q) && { [[ -z $ids ]] || docker rm -fv $ids; }\n' "$filter"
    if [[ -s $workdir/compose.json ]]; then
      printf '  '
      printf '%q ' "${compose[@]}" down -v
      printf '\n'
      if [[ -z $image ]]; then
        printf '  ids=$(docker image ls -q %q) && { [[ -z $ids ]] || docker image rm %q; }\n' "$project-picus" "$project-picus"
      fi
    fi
    printf '确认本次验收资源均已清理后，删除工作目录 %q。\n' "$workdir"
  } >&2
  exit 1
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
: > "$cookies"

wait_for() {
  local deadline=$((SECONDS + $1))
  shift
  until "$@"; do
    (( SECONDS < deadline )) || return 1
    sleep 1
  done
}

api() {
  local path=$1
  shift
  curl -fsS --noproxy '*' --max-time 5 -b "$cookies" -H 'Content-Type: application/json' "$@" "$base/api/v1/$path"
}

edge_exec() {
  MSYS_NO_PATHCONV=1 docker exec "$@"
}

refresh_url() {
  local address
  address=$("${compose[@]}" port picus 8080) || return 1
  base=http://${address%$'\r'}
}

healthy() {
  curl -fs --noproxy '*' --max-time 3 "$base/healthz" >/dev/null
}

credential_hash() {
  edge_exec "$edge" sha256sum /var/lib/picus-edge/credential.json | cut -d ' ' -f 1
}

enroll() {
  local login token
  # Start only the platform and database, with project-generated container names and an
  # ephemeral loopback port. Keep the dev configuration and project-owned state volumes.
  unset POSTGRES_USER POSTGRES_DB POSTGRES_PASSWORD IMAGE_REGISTRY GRAFANA_ADMIN_PASSWORD
  docker compose -p "$project" --env-file "$dev_env" -f "$root/deploy/compose.yaml" config --format json |
    jq --arg image "$image" --arg build_tag "$project-picus" --arg label "$run_label" --arg run "$project" '
      .services |= with_entries(select(.key == "picus" or .key == "postgres") |
        del(.value.container_name) | .value.labels[$label] = $run) |
      .services as $services |
      .services[] |= (if has("depends_on") then
        .depends_on |= with_entries(select(.key as $name | $services | has($name)))
      else . end) |
      [.services[].volumes[]? | select(.type == "volume") | .source] as $volumes |
      .volumes |= with_entries(select(.key as $name | $volumes | index($name) != null)) |
      .services.picus.ports = [{target: 8080, host_ip: "127.0.0.1"}] |
      .services.picus |= (if $image == "" then .image = $build_tag else .image = $image | del(.build) end)
    ' > "$workdir/compose.json" || return 1
  if [[ -n $image ]]; then
    "${compose[@]}" up -d --no-build picus || return 1
  else
    "${compose[@]}" up -d --build picus || return 1
  fi
  refresh_url && wait_for 90 healthy || return 1
  # The isolated dev stack starts with the documented bootstrap account.
  login=$(api auth/login -c "$cookies" --data '{"username":"admin","password":"123456"}') || return 1
  if jq -e '.must_change_password' >/dev/null <<< "$login"; then
    api auth/password --data '{"current_password":"123456","new_password":"compat-throwaway"}' || return 1
  fi
  token=$(api devices/enrollment-tokens --data '{}' | jq -ej '.token | strings | select(length > 0)') || return 1

  edge=$(docker create --platform linux/amd64 --network "${project}_default" --hostname compat-legacy-edge \
    --label "$run_label=$project" \
    alpine:3.21 sh -ec '
      while [ ! -s /var/lib/picus-edge/credential.json ]; do sleep 1; done
      exec picus-edge run
    ') || return 1
  docker start "$edge" >/dev/null || return 1
  edge_exec -i "$edge" sh -ec 'cat > /usr/local/bin/picus-edge; chmod 0755 /usr/local/bin/picus-edge' < "$binary" || return 1
  old_version=$(edge_exec "$edge" picus-edge version) && [[ -n $old_version ]] || return 1
  printf '%s\n' "$token" | edge_exec -i "$edge" sh -ec '
    IFS= read -r PICUS_EDGE_TOKEN
    export PICUS_EDGE_TOKEN
    exec picus-edge enroll --server http://picus:8080 --insecure
  ' || return 1
  credential=$(credential_hash) && [[ -n $credential ]] || return 1
  device_id=$(edge_exec "$edge" cat /var/lib/picus-edge/credential.json | jq -ej '.device_id | numbers | select(. > 0)') || return 1
  device_matches '.device.id == $id'
}

device_matches() {
  [[ -n $device_id ]] || return 1
  api "devices/$device_id" 2>/dev/null |
    jq -e --argjson id "$device_id" --arg version "$old_version" "$1" >/dev/null
}

wait_for_device() {
  [[ -n $device_id ]] && wait_for "$1" device_matches "$2"
}

device_timestamp() {
  local stamp
  stamp=$(api "devices/$device_id" 2>/dev/null | jq -ej "$1 | strings") || return 1
  date -u -d "$stamp" +%s%N
}

timestamp_after() {
  local stamp
  stamp=$(device_timestamp "$1") && [[ $stamp -gt $2 ]]
}

online='.device.status == "online" and .device.edge_version == $version'
protocol='.device.edge_link.protocol == 1'
live_link="$online and $protocol"
heartbeat() {
  local before
  [[ -n $device_id ]] || return 1
  before=$(wait_for 30 device_timestamp '.device.metrics.at') &&
    wait_for 45 timestamp_after '.device.metrics.at' "$before"
}

inspection_finished() {
  local detail
  detail=$(api "inspections/runs/$1" 2>/dev/null) || return 1
  jq -e '.run.finished_at != null' >/dev/null <<< "$detail" && printf '%s\n' "$detail"
}

read_only_rpc() {
  local body task run inspection
  [[ -n $device_id ]] || return 1
  body=$(jq -nc --argjson id "$device_id" \
    '{name:"Edge compatibility", device_ids:[$id], checks:[{id:"time"}], interval_minutes:5, enabled:false}') || return 1
  task=$(api inspections/tasks --data "$body" | jq -ej '.id | numbers') || return 1
  run=$(api "inspections/tasks/$task/run" -X POST | jq -ej '.id | numbers') || return 1
  inspection=$(wait_for 60 inspection_finished "$run") || return 1
  # A numeric clock offset requires a real inspect.run response from this Edge.
  jq -e --argjson id "$device_id" '
    any(.results[]; .device_id == $id and .check_id == "time" and
      any(.readings[]; (.value | type) == "number" and .error == ""))
  ' >/dev/null <<< "$inspection"
}

reconnected() {
  device_matches "$live_link" && timestamp_after '.device.last_seen_at' "$1"
}

edge_reconnect() {
  device_matches "$live_link" && docker stop "$edge" >/dev/null &&
    wait_for_device 60 '.device.id == $id and .device.edge_link == null' &&
    docker start "$edge" >/dev/null &&
    wait_for_device 60 "$live_link" && [[ $(credential_hash) == "$credential" ]]
}

platform_reconnect() {
  local before old_container new_container edge_started
  [[ -n $device_id ]] || return 1
  before=$(device_timestamp '.device.last_seen_at') || return 1
  old_container=$("${compose[@]}" ps -q picus) || return 1
  edge_started=$(docker inspect -f '{{.State.StartedAt}}' "$edge") || return 1
  "${compose[@]}" up -d --no-deps --force-recreate --no-build picus || return 1
  new_container=$("${compose[@]}" ps -q picus) || return 1
  [[ -n $new_container && $new_container != "$old_container" ]] &&
    refresh_url && wait_for 90 healthy && wait_for 60 reconnected "$before" &&
    [[ $(docker inspect -f '{{.State.StartedAt}}' "$edge") == "$edge_started" &&
       $(credential_hash) == "$credential" ]]
}

failures=0
check() {
  local label=$1
  shift
  if "$@"; then
    printf 'PASS %s\n' "$label"
  else
    printf 'FAIL %s\n' "$label"
    failures=$((failures + 1))
  fi
}

check '指定的 Edge 注册成功' enroll
check "设备在线且版本与指定的 Edge 一致（${old_version:-未知}）" wait_for_device 60 "$online"
check '协商协议为 1' wait_for_device 15 "$protocol"
check '心跳推进 metrics.at' heartbeat
check '只读巡检 RPC（inspect.run 时间检查）' read_only_rpc
check '重启 Edge 后重连，凭据未变' edge_reconnect
check '单独重建平台后重连，Edge 版本与凭据未变' platform_reconnect
exit "$failures"
