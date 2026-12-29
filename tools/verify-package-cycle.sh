#!/bin/sh
# Run inside verify-install's network-less DinD, never on the operator's Docker daemon.
set -eu
[ "${PICUS_PACKAGE_CYCLE:-}" = 1 ] || { echo 'Use verify-install.sh --release.' >&2; exit 2; }

# Installed sites may keep serving in degraded mode. A full delivery must also bring
# up the observation stack, including the services with no Compose healthcheck.
wait_stack() {
  probe=$1 port=$2 scope=$3
  set -- picus postgres
  if [ "$scope" = full ]; then set -- "$@" prometheus alertmanager loki tempo otel-collector grafana; fi
  deadline=$(($(date +%s) + 120))
  while :; do
    if docker inspect --type container -f '{{.Name}} {{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' \
         "$@" >/tmp/stack 2>&1 &&
       awk -v n="$#" '$2 != "running" || ($3 != "healthy" && $3 != "none") {exit 1} END {if (NR != n) exit 1}' /tmp/stack &&
       wget -T 5 -S -O /tmp/probe "http://127.0.0.1:$port/$probe" 2>/tmp/headers &&
       awk '/HTTP\// { if ($2 != 200) exit 1; count++ } END { if (count != 1) exit 1 }' /tmp/headers; then
      case "$probe:$(cat /tmp/probe)" in
        'readyz:{"status":"ready"}') state=ready; return 0 ;;
        'healthz:{"status":"ok"}') state=legacy; return 0 ;;
        'readyz:{"status":"degraded"}') if [ "$scope" = lite ]; then state=degraded; return 0; fi ;;
      esac
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "Incomplete $scope stack or invalid $probe response" >&2
      cat /tmp/stack >&2
      return 1
    fi
    sleep 2
  done
}

if [ "$1" = --check-services ]; then
  wait_stack readyz "$2" "$3"
  printf 'stack %s: %s\n' "$3" "$state"
  exit 0
fi
phase=$1 arch=$2 old=$3 new=$4 old_probe=$9
images=$(docker image ls -q)
containers=$(docker ps -aq)
test -z "$images$containers"
test "$(docker info --format '{{.Architecture}}' | sed 's/x86_64/amd64/;s/aarch64/arm64/')" = "$arch"
mkdir /packages
cd /packages

unpack() {
  platform=picus-$1-linux-$arch.tar.gz
  bundle=picus-$1-images-$arch.tar.gz
  # Recheck the mounted bytes, then use only this private copy of the installer.
  printf '%s  /input/%s\n' "$2" "$platform" "$3" "$bundle" | sha256sum -c - >&2
  manifest=$(tar -xOzf "/input/$bundle" manifest.json)
  case $manifest in *\"picus/picus:"$1"\"*) ;; *) echo "wrong bundle: $bundle" >&2; exit 1 ;; esac
  tar -xzf "/input/$platform"
  ln -s "/input/$bundle" "$bundle"
  printf '%s  %s\n' "$3" "$bundle" > "$bundle.sha256"
}
operate() {
  version=$1 command=$2
  shift 2
  sh "/packages/picus-$version-linux-$arch/install.sh" "$command" \
    --bundle "/packages/picus-$version-images-$arch.tar.gz" "$@" </dev/null >&2
}
sql() { docker exec postgres psql -X -v ON_ERROR_STOP=1 -U picus -d picus -Atqc "$1"; }
installed_record() (
  cd "$1"
  for field in VERSION BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
    [ ! -f "$field" ] || sha256sum "$field"
  done
)
seed() {
  sql "UPDATE site_notes SET content='release-$1', updated_by='fixture',
       updated_at='2026-01-02 03:04:05+00' WHERE id=1" >/dev/null
  # Never enqueue a message. A disabled channel and an inert failed delivery
  # exercise the authorization backfill without a receiver or credentials.
  case "$1" in
    before)
      sql "WITH channel AS (
             INSERT INTO notify_channels(name,kind,enabled,target_hint,credentials)
             VALUES ('picus-release-check','webhook',false,'offline',decode('', 'hex')) RETURNING id
           )
           INSERT INTO notify_deliveries(channel_id,event,title,message,status)
           SELECT id,'test','release-before','{}'::jsonb,'failed' FROM channel" >/dev/null ;;
    changed)
      sql "UPDATE notify_deliveries SET title='release-changed'
           WHERE channel_id=(SELECT id FROM notify_channels WHERE name='picus-release-check')" >/dev/null ;;
  esac
}
checkpoint() {
  stage=$1 version=$2 probe=$3
  test "$(cat /opt/picus/VERSION)" = "$version"
  actual=$(docker inspect -f '{{.Image}}' picus)
  test "$actual" = "$(docker image inspect -f '{{.Id}}' "picus/picus:$version")"
  wait_stack "$probe" 5280 full
  # Readiness alone does not exercise createdb or the ordering assumptions
  # of existing indexes. Include the template used to create rollback DBs.
  mismatches=$(sql "SELECT datname FROM pg_database
    WHERE datname IN (current_database(), 'postgres', 'template1')
      AND datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid)")
  if [ -n "$mismatches" ]; then
    printf 'PostgreSQL collation mismatch at %s: %s\n' "$stage" "$mismatches" >&2
    exit 1
  fi
  inputs=-
  # Compare actual containers, including short-lived setup services. The
  # previous original may predate image locks, so keep its before/after pair.
  docker inspect --type container -f '{{.Config.Image}} {{.Image}}' picus picus-config postgres \
    prometheus alertmanager-config alertmanager loki tempo-init tempo otel-collector grafana >/tmp/images
  if [ "$version" = "$new" ]; then
    package=/packages/picus-$version-linux-$arch
    cmp "$package/BUILD_COMMIT" /opt/picus/BUILD_COMMIT
    manifest_sum=$(sha256sum < "$package/SHA256SUMS")
    test "$(cat /opt/picus/PACKAGE_MANIFEST_DIGEST)" = "sha256:${manifest_sum%% *}"
    if [ "$stage" != fresh ]; then installed_record /opt/picus/previous | cmp /tmp/original-record -; fi
    lock=$package/images/LOCK
    awk 'NR == FNR {want[$3]=$4; next}
      !($1 in want) || $2 != want[$1] {exit 1}
      {seen[$1]=1}
      END {for (name in want) if (!seen[name]) exit 1}' "$lock" /tmp/images
    inputs=$(sha256sum < "$lock")
    inputs=sha256:${inputs%% *}
  elif [ "$stage" = previous ]; then
    cp /tmp/images /tmp/original-images
    installed_record /opt/picus >/tmp/original-record
  else
    cmp /tmp/original-images /tmp/images
    installed_record /opt/picus | cmp /tmp/original-record -
  fi
  row=$(sql "SELECT content,updated_by,updated_at AT TIME ZONE 'UTC' FROM site_notes WHERE id=1")
  delivery=$(sql "SELECT d.title,d.status,c.enabled,COALESCE(to_jsonb(d)->>'target_revision','legacy')
                  FROM notify_deliveries d JOIN notify_channels c ON c.id=d.channel_id
                  WHERE c.name='picus-release-check'")
  migrations=$(sql "SELECT string_agg(version_id::text, ',' ORDER BY version_id)
                    FROM goose_db_version WHERE is_applied AND version_id>0")
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$stage" "$version" "$actual" "$state" "$row" "$delivery" "$migrations" "$inputs"
}

unpack "$new" "$7" "$8"
if [ "$phase" = fresh ]; then
  operate "$new" install
  seed clean
  checkpoint fresh "$new" readyz
  exit 0
fi
unpack "$old" "$5" "$6"
operate "$old" install
seed before
checkpoint previous "$old" "$old_probe"
operate "$new" upgrade-check
operate "$new" upgrade --yes
checkpoint upgrade "$new" readyz
# Without the mutation a no-op rollback could appear to have restored the old data.
seed changed
checkpoint changed "$new" readyz
# Preserve one dependency by ID while its usual tag is moved in the isolated daemon.
dependency=$(awk '$2 == "obs" {print $3; exit}' "$lock")
docker tag "$dependency" picus-verify:cached
sh /opt/picus/install.sh rollback --yes </dev/null >&2
checkpoint rollback "$old" "$old_probe"
# Reuse the verified local baseline without loading the full archive again.
docker tag "picus/picus:$old" "$dependency"
sh "/packages/picus-$new-linux-$arch/install.sh" upgrade --yes </dev/null >&2
checkpoint reupgrade "$new" readyz
