#!/bin/sh
# 用法：sh tools/verify-upgrade-offline.sh
# 只运行安装脚本，所有 Docker 调用均由本地替身处理。
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
  printf '失败：%s\n' "$*" >&2
  if [ -f "${output:-}" ]; then cat "$output" >&2; fi
  if [ -f "${VERIFY_LOG:-}" ]; then
    printf '%s\n' 'Docker 调用记录：' >&2
    cat "$VERIFY_LOG" >&2
  fi
  exit 1
}

(
  data=$work/failed-data-restore
  backup=$work/failed-data-backup
  output=$work/failed-data-restore.out
  mkdir -p "$data/skills/existing" "$data/skills/added" "$data/aaa" "$backup/skills/existing"
  printf '%s\n' 'current skill' > "$data/skills/existing/SKILL.md"
  printf '%s\n' 'added skill' > "$data/skills/added/SKILL.md"
  printf '%s\n' 'top-level file' > "$data/skills/local.txt"
  printf '%s\n' 'occupied directory' > "$data/aaa/child"
  printf '%s\n' 'backed-up skill' > "$backup/skills/existing/SKILL.md"
  printf '%s\n' 'conflicting file' > "$backup/aaa"
  printf '%s\n' 'earlier archive member' > "$backup/overlay-first"
  cp -R "$data/skills" "$work/skills-before"
  tar -C "$backup" -cf "$backup/picus-data.tar" overlay-first skills aaa

  # Run the same volume command as rollback, against a local directory.
  dc() {
    while [ "$1" != -c ]; do shift; done
    sh -c "$2" sh "$data" "$5"
  }
  eval "$(sed -n '/^replace_data() {/,/^}/p' "$repo/deploy/install.sh")"
  if replace_data "$backup" rollback > "$output" 2>&1; then
    fail '数据卷解包遇到文件和非空目录冲突时应失败'
  fi
  [ -f "$data/overlay-first" ] || fail '未模拟解包中途失败'
  diff -r "$work/skills-before" "$data/skills" || fail '解包失败后原技能目录未完整恢复'
  set -- "$data"/.picus-skills-old.* "$data"/skills.bak-*
  [ "$#" -eq 2 ] && [ ! -e "$1" ] && [ ! -e "$2" ] || fail '回退失败后仍有留存或临时目录'
  printf '%s\n' '通过：数据卷解包中途失败时完整移回原技能目录'
)

(
  release_ge_source=$(sed -n '/^release_ge() {/,/^}/p' "$repo/deploy/install.sh")
  [ -n "$release_ge_source" ] || fail '安装脚本缺少 release_ge 函数'
  eval "$release_ge_source"
  while read -r expected a b; do
    actual=0
    release_ge "$a" "$b" || actual=$?
    [ "$actual" -eq "$expected" ] || fail "release_ge $a $b 返回 $actual，预期为 $expected"
  done <<'VERSIONS'
0 0.1.0 0.1.0-rc.1
1 0.1.0-rc.1 0.1.0
0 0.1.0-rc.10 0.1.0-rc.2
1 0.1.0-rc.2 0.1.0-rc.10
0 0.1.0-rc.1 0.1.0-beta
1 0.1.0-1 0.1.0-alpha
0 0.1.1 0.1.0
0 0.1.0-rc.1 0.1.0-rc.1
0 1.0.0 0.9.9
1 0.1.0-rc 0.1.0-rc.1
1 0.1.0-RC 0.1.0-rc
0 0.1.0-rc.1+first 0.1.0-rc.1+second
1 0.1.0-rc.9007199254740992 0.1.0-rc.9007199254740993
0 0.1.6-0.local.10 0.1.6-0.local.9
0 0.1.6-rc.1 0.1.6-0.local.10
0 0.1.6 0.1.6-rc.1
1 0.1.6 0.1.7-0.local.1
VERSIONS
)
printf '%s\n' '通过：发布版本按 SemVer 排序'

old_version=0.1.0
VERIFY_VERSION=0.1.1
VERIFY_REGISTRY=offline.invalid/
case $(uname -m) in
  x86_64 | amd64) VERIFY_ARCH=amd64 ;;
  aarch64 | arm64) VERIFY_ARCH=arm64 ;;
  *) VERIFY_ARCH=$(uname -m) ;;
esac
printf '{"os":"linux","architecture":"%s","label":"platform"}' "$VERIFY_ARCH" > "$work/platform.json"
printf '{"os":"linux","architecture":"%s","label":"dependency"}' "$VERIFY_ARCH" > "$work/dependency.json"
VERIFY_PACKAGE_ID=sha256:$(sha256sum < "$work/platform.json" | awk '{print $1}')
VERIFY_DEP_ID=sha256:$(sha256sum < "$work/dependency.json" | awk '{print $1}')
export VERIFY_VERSION VERIFY_REGISTRY VERIFY_ARCH VERIFY_PACKAGE_ID VERIFY_DEP_ID
setup_package() {
  pkg=$work/picus-$VERIFY_VERSION-linux-$VERIFY_ARCH
  mkdir -p "$pkg/images"
  for file in install.sh application.template.yaml compose.yaml compose.release.yaml compose.external-observability.yaml compose.datadir.yaml; do
    cp "$repo/deploy/$file" "$pkg/"
  done
  cp -R "$repo/deploy/config" "$repo/deploy/catalog.d" "$repo/deploy/bin" "$pkg/"
  rm -rf "$pkg/config/rules/tests" "$pkg/config/rules/pack/src" "$pkg/config/dev"
  printf '%s\n' "$VERIFY_VERSION" > "$pkg/VERSION"
  printf '%s\n' "$VERIFY_VERSION" > "$pkg/EDGE_VERSION"
  printf '%040d\n' 123 > "$pkg/BUILD_COMMIT"
  printf '假镜像，仅供 docker load 替身读取\n' > "$pkg/images/picus-$VERIFY_VERSION.tar.gz"
  cp "$repo/deploy/verify-images.sh" "$pkg/images/verify.sh"
  # The Docker double has one platform build and one tiny shared dependency.
  printf 'linux/%s core picus/picus:%s %s package\n' "$VERIFY_ARCH" "$VERIFY_VERSION" "$VERIFY_PACKAGE_ID" > "$pkg/images/LOCK"
  awk -v arch="$VERIFY_ARCH" -v digest="$VERIFY_DEP_ID" '
    $1 == "image:" && !seen[$2]++ {
      sub(/^.*[}]/, "", $2); repo = $2; sub(/:[^:]+$/, "", repo)
      if (!index(repo, "/")) repo = "library/" repo
      print "linux/" arch, (repo == "pgvector/pgvector" ? "core" : "obs"), $2, digest, "docker.io/" repo "@" digest
    }' "$pkg/compose.yaml" >> "$pkg/images/LOCK"
  (cd "$pkg" && find . -type f ! -path ./SHA256SUMS -exec sha256sum {} \; > SHA256SUMS)
}
assert_package_record() {
  cmp "$pkg/BUILD_COMMIT" "$install/BUILD_COMMIT" || fail '安装目录构建提交与包不符'
  manifest_sum=$(sha256sum < "$pkg/SHA256SUMS")
  [ "$(cat "$install/PACKAGE_MANIFEST_DIGEST")" = "sha256:${manifest_sum%% *}" ] || fail '安装目录的包清单摘要不符'
}
setup_package
mkdir "$work/bin"

cat > "$work/bin/docker" <<'DOCKER'
#!/bin/sh
set -eu
{
  printf 'docker'
  for arg do printf '\t%s' "$arg"; done
  printf '\n'
} >> "$VERIFY_LOG"
fail() { printf '假 Docker：%s\n' "$*" >&2; exit 1; }
# Images: $VERIFY_IMAGES/ids lists the image IDs present, tags/<name> holds the ID a tag points to and
# container the ID the picus container was created from (no file: no container).
tag_file() { printf '%s/tags/%s' "$VERIFY_IMAGES" "$(printf '%s' "$1" | tr '/:' '__')"; }
resolve() {
  case $1 in
    sha256:*) grep -Fxq "$1" "$VERIFY_IMAGES/ids" && printf '%s\n' "$1" ;;
    *) [ -f "$(tag_file "$1")" ] && cat "$(tag_file "$1")" ;;
  esac
}
set_tag() { printf '%s\n' "$2" > "$(tag_file "$1")"; grep -Fxq "$2" "$VERIFY_IMAGES/ids" || printf '%s\n' "$2" >> "$VERIFY_IMAGES/ids"; }
env_value() { sed -n "s/^$1=//p" "$compose_env" | tail -n 1 | tr -d "'\""; }
database_host() {
  host=$(sed -n 's/^  host: //p' "$1")
  printf '%s\n' "${host:-postgres}"
}
picus_volume() {
  case $* in
    'sha256sum /etc/picus/application.yaml') sha256sum < "$VERIFY_IMAGES/applied.yaml" ;;
    'picus config get database.host') database_host "$VERIFY_IMAGES/applied.yaml" ;;
    'tar -C /data -cf - .')
      tar -C "$VERIFY_DATA_ROOT/picus" -cf - .
      [ -z "${VERIFY_EDIT_CONFIG:-}" ] || cp "$VERIFY_EDIT_CONFIG" "${compose_env%/*}/application.yaml" ;;
    *) fail "未模拟的卷读取：$*" ;;
  esac
}

case $1 in
  compose)
    shift
    while [ "$#" -gt 0 ]; do
      case $1 in
        --env-file) compose_env=$2; shift 2 ;;
        -p | -f) shift 2 ;;
        *) break ;;
      esac
    done
    case "$1 ${2:-}" in
      'version --short') printf '%s\n' 2.30.0 ;;
      'config --services')
        [ -z "${VERIFY_CONFIG_ERROR:-}" ] || exit 1
        [ -n "${VERIFY_NO_PLATFORM:-}" ] || printf '%s\n' picus
        printf '%s\n' picus-config postgres prometheus alertmanager-config alertmanager loki tempo-init tempo otel-collector grafana
        [ -z "${VERIFY_EXTRA_SERVICE:-}" ] || printf '%s\n' "$VERIFY_EXTRA_SERVICE" ;;
      'config --images')
        printf '%s\n' "${VERIFY_REGISTRY}picus/picus:$(env_value IMAGE_TAG)"
        [ -z "${VERIFY_INCOMPLETE_SET:-}" ] || exit 0
        awk -v reg="$VERIFY_REGISTRY" '$1 == "image:" {sub(/^.*[}]/, "", $2); print reg $2}' compose.yaml ;;
      'ps ' | 'ps -a') ;;
      'ps --status')
        [ -z "${VERIFY_PS_ERROR:-}" ] || exit 1
        for service in picus postgres prometheus alertmanager loki tempo otel-collector grafana; do
          if [ "$service" = picus ] && { [ -n "${VERIFY_STOPPED:-}" ] || [ ! -f "$VERIFY_IMAGES/container" ]; }; then continue; fi
          case " ${VERIFY_MISSING_SERVICES:-} " in *" $service "*) continue ;; esac
          printf '%s\n' "$service"
        done ;;
      'ps -aq')
        if [ "${3:-}" = postgres ]; then
          printf '%s\n' "${VERIFY_PG_CONTAINERS-postgres-id}"
          exit 0
        fi
        [ "$#" != 2 ] || printf '%s\n' dependency-id
        [ ! -f "$VERIFY_IMAGES/container" ] || printf '%s\n' picus-id ;;
      'ps -q')
        [ -e "$VERIFY_IMAGES/postgres-stopped" ] || [ ! -s "$VERIFY_DATA_ROOT/postgres/PG_VERSION" ] || printf '%s\n' postgres-id ;;
      'exec -T')
        case "$3 $4 ${5:-} ${6:-}" in
          'postgres sh -c pg_dump '*)
            printf '%s\n' pg_dump >> "$VERIFY_EVENTS"
            if [ -n "${VERIFY_BAD_DUMP:-}" ]; then printf '%s\n' 'valid TOC, truncated data'; else printf '%s\n' 'fake pg_dump'; fi ;;
          'postgres sh -c pg_restore --exit-on-error --file=/dev/null')
            printf '%s\n' 'decode dump' >> "$VERIFY_EVENTS"
            [ "$(cat)" = 'fake pg_dump' ] || exit 1 ;;
          'postgres sh -c pg_restore -l')
            [ "$(cat)" != corrupt ] || exit 1
            if [ -n "${VERIFY_TRUNCATE_FRESH:-}" ]; then
              set -- "$VERIFY_TRUNCATE_FRESH"/picus-backup-*/db.dump
              [ "$#" = 2 ] || fail '没有找到本次备份和上次备份'
              printf 'cut' > "$2"
            fi
            printf '%s\n' 'pg_restore -l' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c pg_restore '*)
            cat > /dev/null
            [ "$8" = "$(cat "$VERIFY_IMAGES/scratch")" ] || fail '恢复没有使用本次创建的临时库'
            if [ -n "${VERIFY_HUP_RESTORE:-}" ]; then
              kill -HUP "$(cat "${compose_env%/*}/.restore.lock/pid")" || fail '无法发送 HUP'
            fi
            if [ -n "${VERIFY_PAUSE_RESTORE:-}" ]; then
              : > "$VERIFY_IMAGES/restore-paused"
              attempts=0
              until [ -f "$VERIFY_IMAGES/restore-release" ]; do
                attempts=$((attempts + 1))
                [ "$attempts" -lt 20 ] || fail '等待测试放行超时'
                sleep 1
              done
            fi
            printf '%s\n' 'pg_restore picus_restore' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c dropdb '*)
            case $8 in
              picus_restore_*)
                [ "$8" = "$(cat "$VERIFY_IMAGES/scratch")" ] || fail '试图删除不同的临时库'
                rm "$VERIFY_IMAGES/scratch"
                printf '%s\n' 'dropdb picus_restore' >> "$VERIFY_EVENTS" ;;
              picus_prev_*)
                [ "$8" = "$(cat "$VERIFY_IMAGES/retained")" ] || fail '试图删除不同的原库'
                [ -f "$VERIFY_IMAGES/healthy" ] || fail '平台健康检查前删除了原库'
                rm "$VERIFY_IMAGES/retained"
                printf '%s\n' 'dropdb picus_prev' >> "$VERIFY_EVENTS" ;;
              *) fail '试图删除正式库' ;;
            esac ;;
          'postgres sh -c createdb '*)
            case $8 in picus_restore_[0-9]*_[0-9]*) ;; *) fail '临时库名缺少时间和 PID' ;; esac
            [ ! -e "$VERIFY_IMAGES/scratch" ] || fail '重复创建临时库'
            printf '%s\n' "$8" > "$VERIFY_IMAGES/scratch"
            printf '%s\n' 'createdb picus_restore' >> "$VERIFY_EVENTS" ;;
          'postgres sh -c psql '* | 'postgres sh -c PGPASSWORD="$POSTGRES_PASSWORD" psql -w -h postgres '*)
            query=$(cat)
            case $query in
              'SELECT system_identifier FROM pg_control_system();')
                case $6 in PGPASSWORD=*) [ -z "${VERIFY_WRONG_STATION:-}" ] || exit 1 ;; esac
                printf '%s\n' "${VERIFY_DATABASE_ID:-5787213827046133840}" ;;
              *pg_database_collation_actual_version*)
                printf '%s\n' "${VERIFY_DB_PROFILE:-17|2.36|0.8.7}" ;;
              *"VALUES ('database_restore_pending', '{}', 1, 'infinity');")
                [ "$8" = "$(cat "$VERIFY_IMAGES/scratch")" ] || fail '恢复标记未写入恢复出来的库'
                printf '%s\n' 'restore marker' >> "$VERIFY_EVENTS"
                : > "$VERIFY_IMAGES/restore-marker" ;;
              'ALTER DATABASE :"live" RENAME TO :"previous";'*)
                [ -f "$VERIFY_IMAGES/restore-marker" ] || fail '切换前缺少数据库恢复标记'
                case $6 in *' -1 -f - '*) ;; *) fail '两个改名未使用同一事务' ;; esac
                case $8 in picus_prev_[0-9]*_[0-9]*) ;; *) fail '原库没有改为唯一的 prev 名称' ;; esac
                [ "$9" = "$(cat "$VERIFY_IMAGES/scratch")" ] || fail '切换使用了不同的临时库'
                printf '%s\n' "$query" | grep -Fxq 'ALTER DATABASE :"scratch" RENAME TO :"live";' || fail '缺少第二次改名'
                [ "${VERIFY_SWAP_INTERRUPTED:-}" != before ] || exit 1
                printf '%s\n' "$8" > "$VERIFY_IMAGES/retained"
                rm "$VERIFY_IMAGES/scratch"
                printf '%s\n' 'switch database' >> "$VERIFY_EVENTS"
                [ "${VERIFY_SWAP_INTERRUPTED:-}" != after ] ;;
              *'FROM pg_database WHERE datname'*)
                if [ ! -e "$VERIFY_IMAGES/retained" ] && [ -f "$VERIFY_IMAGES/scratch" ]; then
                  printf '%s\n' before
                elif [ -f "$VERIFY_IMAGES/retained" ] && [ ! -e "$VERIFY_IMAGES/scratch" ]; then
                  printf '%s\n' after
                fi ;;
              *schema_lineage*)
                case ${8:-} in
                  *_restore*)
                    printf '%s\n' 'lineage picus_restore' >> "$VERIFY_EVENTS"
                    printf '%s\n' "${VERIFY_RESTORE_LINEAGE:-ok}" ;;
                  *)
                    printf '%s\n' 'lineage picus' >> "$VERIFY_EVENTS"
                    if [ -e "$VERIFY_IMAGES/unmigrated" ]; then printf 'empty\n'; else printf '%s\n' "${VERIFY_LINEAGE:-ok}"; fi ;;
                esac ;;
              *goose_db_version*)
                printf '%s\n' 'count rows' >> "$VERIFY_EVENTS"
                printf '%s\n' 'goose_db_version 1' ;;
              *) fail '未模拟的 psql 查询' ;;
            esac ;;
          'picus tar '* | 'picus sha256sum '* | 'picus picus config get')
            [ -z "${VERIFY_STOPPED:-}" ] && [ -f "$VERIFY_IMAGES/container" ] || fail '平台已停机'
            shift 3
            picus_volume "$@" ;;
          'picus wget -q -O')
            case "$*" in
              */readyz)
                case ${VERIFY_READY:-ready} in
                  unavailable) exit 1 ;;
                  html) printf '<html>Picus</html>\n'; exit 0 ;;
                  ready | degraded) printf '{"status":"%s"}\n' "${VERIFY_READY:-ready}" ;;
                  *) fail '未模拟的就绪状态' ;;
                esac ;;
              */healthz) printf '{"status":"ok"}\n' ;;
              *) fail "未模拟的探针：$*" ;;
            esac
            : > "$VERIFY_IMAGES/healthy" ;;
          *) fail "未模拟的 exec：$*" ;;
        esac ;;
      'stop picus')
        rm -f "$VERIFY_IMAGES/healthy"
        printf '%s\n' 'stop picus' >> "$VERIFY_EVENTS" ;;
      'run --rm')
        case "$*" in
          'run --rm --no-deps -T --entrypoint sha256sum picus '* | \
          'run --rm --no-deps -T --entrypoint picus picus '* | \
          'run --rm --no-deps -T --entrypoint tar picus '*)
            entrypoint=$6
            shift 7
            picus_volume "$entrypoint" "$@" ;;
          *'--entrypoint sh picus -c '*)
            while [ "$1" != -c ]; do shift; done
            sh -c "$2" sh "$VERIFY_DATA_ROOT/picus" "$5" || exit 1
            printf '%s\n' 'restore /data' >> "$VERIFY_EVENTS" ;;
          *) fail "未模拟的 compose run：$*" ;;
        esac ;;
      'up --no-start' | 'up -d')
        if [ "$2" = --no-start ] && [ -n "${VERIFY_FAIL_CREATE:-}" ]; then exit 1; fi
        grep -Fxq "DATA_ROOT='$VERIFY_DATA_ROOT'" "$compose_env" || fail "升级没有使用带数据目录的新配置"
        for dir in picus postgres prometheus prometheus-rules alertmanager-config alertmanager loki tempo grafana; do
          [ -d "$VERIFY_DATA_ROOT/$dir" ] || fail "$1 $2 前缺少数据目录 $VERIFY_DATA_ROOT/$dir"
        done
        if [ "$*" = 'up -d --pull never --no-build --no-deps postgres' ]; then
          [ ! -e "$VERIFY_IMAGES/postgres-stopped" ] || fail '原容器停机时不能按漂移的标签重建数据库'
          if [ ! -s "$VERIFY_DATA_ROOT/postgres/PG_VERSION" ]; then
            read -r volume expected pending < "${compose_env%/*}/.picus-data"
            [ "$expected" = initialize ] && [ "${#pending}" -eq 64 ] && [ "$volume" = "$(cat "$VERIFY_DATA_ROOT/.picus-volume")" ] ||
              fail '没有首次安装授权就启动了空数据库'
            mkdir "$VERIFY_DATA_ROOT/postgres/global"
            printf '%s\n' 17 > "$VERIFY_DATA_ROOT/postgres/PG_VERSION"
            printf PPPPPPPP > "$VERIFY_DATA_ROOT/postgres/global/pg_control"
            : > "$VERIFY_IMAGES/unmigrated"
            printf '%s\n' initdb >> "$VERIFY_EVENTS"
          fi
          exit 0
        fi
        if [ "$2" = -d ] && [ -n "${VERIFY_FAIL_PLATFORM_START:-}" ]; then exit 1; fi
        printf '%s\n' "$1 $2" >> "$VERIFY_EVENTS"
        if [ "$2" = -d ] && [ -n "${VERIFY_LOKI_AT_START:-}" ]; then
          cp "${compose_env%/*}/config/loki.yaml" "$VERIFY_LOKI_AT_START"
        fi
        # Compose creates the picus container from the image its tag names, unless the test makes it keep
        # the running one.
        if [ "$2" = -d ] && [ -z "${VERIFY_KEEP_CONTAINER:-}" ]; then
          rm -f "$VERIFY_IMAGES/unmigrated"
          ref="$(env_value IMAGE_REGISTRY)picus/picus:$(env_value IMAGE_TAG)"
          resolve "$ref" > "$VERIFY_IMAGES/container" || fail "compose 要启动的镜像 $ref 不存在"
          cp "${compose_env%/*}/application.yaml" "$VERIFY_IMAGES/applied.yaml"
        fi ;;
      *) fail "未模拟的 compose 调用：$*" ;;
    esac ;;
  run)
    if [ "$*" = "run --rm -i --pull never --network none --read-only --entrypoint sh $VERIFY_DEP_ID -es" ]; then
      cat >/dev/null
      printf '%s\n' '17|2.36|0.8.7'
      exit 0
    fi
    shift
    source_config=""
    while [ "$#" -gt 0 ]; do
      case $1 in
        --rm) shift ;;
        --network | --user | --pull) shift 2 ;;
        -v)
          case $2 in *:/etc/picus/application.yaml:ro) source_config=${2%:/etc/picus/application.yaml:ro} ;; esac
          shift 2 ;;
        *) break ;;
      esac
    done
    image_ref=$1
    shift
    case $* in
      "config compose-env --version $VERIFY_VERSION")
        [ "$image_ref" = "picus/picus:$VERIFY_VERSION" ] || fail "配置渲染没有使用新版本镜像：$image_ref"
        printf '%s\n' 'config compose-env' >> "$VERIFY_EVENTS"
        cat "$VERIFY_NEXT_ENV" ;;
      'config get catalog.dir') printf '%s\n' /etc/picus/catalog.d ;;
      'config get database.host')
        [ -f "$source_config" ] || fail '没有挂载 application.yaml'
        database_host "$source_config" ;;
      '--reconcile-restore')
        [ "$image_ref" = "$VERIFY_PACKAGE_ID" ] || fail '回退核对没有使用预检锁定的当前镜像 ID'
        [ -f "$VERIFY_IMAGES/restore-marker" ] && [ -f "$VERIFY_IMAGES/retained" ] || fail '回退核对早于数据库切换'
        printf '%s\n' 'reconcile restore' >> "$VERIFY_EVENTS" ;;
      --confirm-restore=*)
        [ "$image_ref" = "$VERIFY_PACKAGE_ID" ] &&
          [ "$source_config" = "${VERIFY_IMAGES%/*}/install/previous/application.yaml" ] ||
          fail '外置库确认没有使用当前镜像和升级前的配置'
        printf '%s\n' 'confirm external restore' >> "$VERIFY_EVENTS"
        [ "$1" = "--confirm-restore=$(cat "$VERIFY_IMAGES/external-id")" ] || exit 1 ;;
      'catalog check') ;;
      *) fail "未模拟的平台命令：$*" ;;
    esac ;;
  image)
    case "$2 ${3:-} ${4:-}" in
      'inspect -f {{.Os}}/{{.Architecture}} {{.Id}}')
        if [ "$5" = "$VERIFY_DEP_ID" ] && [ -n "${VERIFY_DEP_GONE:-}" ]; then exit 1; fi
        case $5 in
          *picus/picus:*) id=$(resolve "$5") ;;
          "${VERIFY_OLD_PG_ID:-}" | "$VERIFY_REGISTRY"pgvector/pgvector:pg17-legacy) id=$VERIFY_OLD_PG_ID ;;
          *) id=$VERIFY_DEP_ID ;;
        esac
        printf 'linux/%s %s\n' "$VERIFY_ARCH" "$id" ;;
      'save --platform '* | 'save sha256:'*) exit 1 ;;
      'inspect -f {{.Architecture}}') printf '%s\n' "$VERIFY_ARCH" ;;
      'inspect -f {{.Id}}') resolve "$5" ;;
      'inspect '*)
        # Platform images are looked up in the store; every other image is present.
        case $3 in
          sha256:* | picus/picus:* | */picus/picus:*) resolve "$3" > /dev/null ;;
        esac ;;
      *) fail "未模拟的镜像调用：$*" ;;
    esac ;;
  inspect)
    case "$2 $3 $4" in
      '-f {{.Config.Image}} {{.Image}} dependency-id')
        awk -v reg="$VERIFY_REGISTRY" -v id="$VERIFY_DEP_ID" -v old="${VERIFY_OLD_PG_ID:-}" '
          $1 == "image:" {sub(/^.*[}]/, "", $2); print reg $2, ($2=="pgvector/pgvector:pg17-legacy" ? old : id)}' "$VERIFY_IMAGES/../install/compose.yaml" ;;
      '-f {{.MountLabel}} picus-id') printf '%s\n' labels >> "$VERIFY_EVENTS" ;;
      '-f {{.Image}} picus-id') cat "$VERIFY_IMAGES/container" ;;
      '-f {{.Name}} {{.State.Running}} postgres-id')
        if [ -e "$VERIFY_IMAGES/postgres-stopped" ]; then echo '/postgres false'; else echo '/postgres true'; fi ;;
      '-f {{.State.Health.Status}} postgres-id') printf '%s\n' healthy ;;
      *) fail "未模拟的 inspect：$*" ;;
    esac ;;
  start)
    [ "$*" = 'start postgres-id' ] && [ -f "$VERIFY_IMAGES/postgres-stopped" ] || fail "启动了错误的容器：$*"
    rm "$VERIFY_IMAGES/postgres-stopped"
    printf '%s\n' 'start postgres-id' >> "$VERIFY_EVENTS" ;;
  load)
    [ "$2" = -i ] && [ -s "$3" ] || fail "镜像包不存在：$*"
    set_tag "picus/picus:$VERIFY_VERSION" "$VERIFY_PACKAGE_ID"
    printf '%s\n' load >> "$VERIFY_EVENTS" ;;
  tag)
    [ "$#" -eq 3 ] || fail "镜像标签参数错误：$*"
    id=$(resolve "$2") || fail "要打标签的镜像不存在：$2"
    set_tag "$3" "$id" ;;
  info)
    case $* in
      *ServerVersion*) printf '%s\n' '27.3.1 /var/lib/docker' ;;
      *) printf '%s\n' "$VERIFY_ARCH" ;;
    esac ;;
  ps) ;;
  volume)
    if [ "$2 $3" = 'ls -q' ]; then
      [ -z "${VERIFY_VOLUME_ERROR:-}" ] || exit 1
      [ ! -f "$VERIFY_IMAGES/applied.yaml" ] || printf '%s\n' picus-upgrade-offline_picus-config
      exit 0
    fi
    [ "$2" = inspect ] || fail "未模拟的卷调用：$*"
    if [ "$3" = -f ] && [ "$4" = '{{.Options.device}}' ]; then
      printf '%s\n' "${VERIFY_VOLUME_DEVICE:-$VERIFY_DATA_ROOT/postgres}"
      exit 0
    fi
    printf '%s\n' "${VERIFY_VOLUMES:-}" | grep -Fxq "$3" ;;
  *) fail "未模拟的 Docker 调用：$*" ;;
esac
DOCKER
cat > "$work/bin/df" <<'DF'
#!/bin/sh
[ "$1" = -Pk ] || exit 1
printf '%s\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on'
if [ "$2" = "$VERIFY_DATA_ROOT" ] && [ -n "${VERIFY_DATA_KIB:-}" ]; then
  printf 'private-device 8388608 4194304 %s 60%% /private-mount\n' "$VERIFY_DATA_KIB"
  exit 0
fi
case "${VERIFY_FREE_KIB:-4194304}" in
  error) exit 1 ;;
  *) printf 'fixture 8388608 4194304 %s 50%% /\n' "${VERIFY_FREE_KIB:-4194304}" ;;
esac
DF
chmod 755 "$work/bin/docker" "$work/bin/df"
export PATH="$work/bin:$PATH"

write_env() {
  cat <<EOF
COMPOSE_FILE=compose.yaml:compose.release.yaml:compose.datadir.yaml
COMPOSE_PROJECT_NAME=picus-upgrade-offline
IMAGE_REGISTRY=$VERIFY_REGISTRY
IMAGE_TAG=$1
DATA_ROOT='$VERIFY_DATA_ROOT'
HTTP_PORT=127.0.0.1:5280
POSTGRES_USER=picus
POSTGRES_DB=picus
POSTGRES_PASSWORD=fake-password
EOF
}

setup_install() {  # setup_install <scenario name> <installed version> [installed image ID]
  scenario=$work/$1
  install=$scenario/install
  output=$scenario/install.out
  VERIFY_DATA_ROOT=$scenario/data
  VERIFY_LOG=$scenario/docker.log
  VERIFY_EVENTS=$scenario/events
  VERIFY_NEXT_ENV=$scenario/rendered.env
  VERIFY_IMAGES=$scenario/images
  export VERIFY_DATA_ROOT VERIFY_LOG VERIFY_EVENTS VERIFY_NEXT_ENV VERIFY_IMAGES
  mkdir "$scenario"
  # The installed version runs from its own build, tagged under both names.
  mkdir -p "$VERIFY_IMAGES/tags"
  printf '%s\n' "${3:-sha256:installed}" > "$VERIFY_IMAGES/ids"
  cp "$VERIFY_IMAGES/ids" "$VERIFY_IMAGES/container"
  cp "$VERIFY_IMAGES/ids" "$VERIFY_IMAGES/tags/picus_picus_$2"
  cp "$VERIFY_IMAGES/ids" "$VERIFY_IMAGES/tags/$(printf '%s' "$VERIFY_REGISTRY" | tr '/:' '__')picus_picus_$2"
  : > "$VERIFY_LOG"
  : > "$VERIFY_EVENTS"
  mkdir -m 700 "$install" "$VERIFY_DATA_ROOT"
  for dir in picus postgres prometheus prometheus-rules alertmanager-config alertmanager loki tempo grafana; do
    mkdir "$VERIFY_DATA_ROOT/$dir"
  done
  mkdir "$VERIFY_DATA_ROOT/postgres/global"
  printf '%s\n' 17 > "$VERIFY_DATA_ROOT/postgres/PG_VERSION"
  # Eight identical bytes stand for the native uint64 system identifier.
  printf PPPPPPPP > "$VERIFY_DATA_ROOT/postgres/global/pg_control"
  printf '%s\n' 0123456789abcdef0123456789abcdef > "$VERIFY_DATA_ROOT/.picus-volume"
  printf '%s %s\n' 0123456789abcdef0123456789abcdef 5787213827046133840 > "$install/.picus-data"
  cp "$pkg/install.sh" "$pkg"/compose*.yaml "$install/"
  cp -R "$pkg/config" "$pkg/catalog.d" "$install/"
  # Make replacement by the package observable even in the same-version reinstall case.
  for file in "$install/install.sh" "$install"/compose*.yaml; do
    printf '\n%s\n' '# Existing installation' >> "$file"
  done
  printf '%s\n' "$2" > "$install/VERSION"
  write_env "$2" > "$install/.compose.env"
  write_env "$VERIFY_VERSION" > "$VERIFY_NEXT_ENV"
  cat > "$install/application.yaml" <<EOF
database:
  password: fake-password
deploy:
  project: picus-upgrade-offline
  registry: "$VERIFY_REGISTRY"
  data_dir: "$VERIFY_DATA_ROOT"
  ports:
    http: "127.0.0.1:5280"
  observability:
    bundled: true
EOF
  cp "$install/application.yaml" "$VERIFY_IMAGES/applied.yaml"
}

assert_events() {
  events=$(cat "$VERIFY_EVENTS")
  [ "$events" = "$1" ] || fail "Docker 操作顺序不符：$events"
}

assert_unchanged() {
  diff -r "$scenario/before" "$install" >&2 || fail '拒绝后安装目录发生变化'
}

tag_id() {  # tag_id <tag>: the image ID the fake store has for it
  cat "$VERIFY_IMAGES/tags/$(printf '%s' "$1" | tr '/:' '__')" 2> /dev/null || true
}

assert_tags() {  # assert_tags <version> <image ID>: both names of the version point at that image
  for t in "picus/picus:$1" "${VERIFY_REGISTRY}picus/picus:$1"; do
    [ "$(tag_id "$t")" = "$2" ] || fail "标签 $t 指向 $(tag_id "$t")，预期为 $2"
  done
}

setup_install upgrade-check "$old_version"
cp -R "$install" "$scenario/before"
check_files() {
  sh "$pkg/install.sh" upgrade-check --dir "$install" --bundle "$scenario/platform.tar.gz" "$@" > "$output" 2>&1
}
make_bundle() {
  p=${VERIFY_PACKAGE_ID#sha256:}.json d=${VERIFY_DEP_ID#sha256:}.json
  cp "$work/platform.json" "$scenario/$p"
  cp "$work/dependency.json" "$scenario/$d"
  printf layer > "$scenario/layer.tar"
  tags=$(awk '$5 != "package" {printf "%s\"%s\"", sep, $3; sep=","}' "$pkg/images/LOCK")
  printf '[{"Config":"%s","RepoTags":["picus/picus:%s"],"Layers":["layer.tar"]},{"Config":"%s","RepoTags":[%s],"Layers":["layer.tar"]}]\n' \
    "$p" "$1" "$d" "$tags" > "$scenario/manifest.json"
  (cd "$scenario" && tar -czf platform.tar.gz manifest.json "$p" "$d" layer.tar && sha256sum platform.tar.gz > platform.tar.gz.sha256)
}
make_bundle "$VERIFY_VERSION"
check_files || fail '完整匹配的镜像包应通过文件预检'
mv "$pkg/SHA256SUMS" "$scenario/complete-sums"
grep -v 'images/LOCK$' "$scenario/complete-sums" > "$pkg/SHA256SUMS"
if check_files; then fail '镜像锁不在发布包校验清单内仍通过预检'; fi
grep -v 'BUILD_COMMIT$' "$scenario/complete-sums" > "$pkg/SHA256SUMS"
if check_files; then fail '未被清单覆盖的构建提交通过预检'; fi
mv "$pkg/BUILD_COMMIT" "$scenario/commit"
check_files || fail '旧包缺少构建提交时应可预检'
mv "$scenario/commit" "$pkg/BUILD_COMMIT"
mv "$scenario/complete-sums" "$pkg/SHA256SUMS"
VERIFY_FREE_KIB=2048 check_files --min-free-mib 2 || fail '可用空间刚好达到下限时应通过'
if VERIFY_FREE_KIB=2047 check_files --min-free-mib 2; then fail '少 1 KiB 仍通过空间预检'; fi
if VERIFY_FREE_KIB=error check_files; then fail '无法读取空间仍通过预检'; fi
for bad in 0 01 -1 1.2 1000000000; do
  if check_files --min-free-mib "$bad"; then fail "接受了无效空间下限 $bad"; fi
done
if VERIFY_FREE_KIB=1048575 sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
  fail '正式升级跳过了默认空间下限'
fi
[ ! -s "$VERIFY_LOG" ] || fail '空间不足仍调用了 Docker'
printf '%s\n' '通过：升级预检和正式升级均核对可用空间，参数无效或读盘失败时阻断'
assert_unchanged
mkdir "$install/.restore.lock"
if check_files; then fail '恢复锁未阻止预检'; fi
rmdir "$install/.restore.lock"
make_bundle "$old_version"
if check_files; then fail '镜像版本不匹配仍通过预检'; fi
make_bundle "$VERIFY_VERSION"
printf 'changed' >> "$scenario/platform.tar.gz"
if check_files; then fail '损坏的镜像包仍通过预检'; fi
rm "$scenario/platform.tar.gz.sha256"
if check_files; then fail '校验和缺失仍通过预检'; fi
assert_unchanged
[ ! -s "$VERIFY_LOG" ] || fail '升级文件预检调用了 Docker'
printf '%s\n' '通过：升级文件预检只读，识别恢复锁、版本不匹配和校验异常'

for reply in unavailable html; do
  setup_install "upgrade-not-ready-$reply" "$old_version"
  if VERIFY_READY=$reply sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    fail '只有存活探针可用时升级不应成功'
  fi
  grep -Fq '/readyz' "$VERIFY_LOG" || fail '升级未检查就绪状态'
  [ "$(cat "$install/previous/VERSION")" = "$old_version" ] || fail '升级未就绪时应保留回退点'
done
printf '%s\n' '通过：升级拒绝不可用或只返回首页的就绪探针'

setup_install status-degraded "$VERIFY_VERSION"
check_degraded() {
  grep -q '^\[DEGRADED\] ' "$output" || fail '未标明降级'
  if grep -Eq '所有常驻服务都在运行|就绪检查：通过' "$output"; then fail '降级仍报告全站通过'; fi
  for name do
    grep '^\[DEGRADED\] ' "$output" | grep -Fq "$name" || fail "降级未指出缺少 $name"
  done
}
VERIFY_READY=degraded sh "$install/install.sh" status > "$output" 2>&1 || fail '数据源故障阻断了平台'
check_degraded
sources='prometheus alertmanager loki tempo grafana'
VERIFY_MISSING_SERVICES="$sources" sh "$install/install.sh" status > "$output" 2>&1 || fail '可选源未运行阻断了平台'
check_degraded prometheus alertmanager loki tempo grafana
if VERIFY_MISSING_SERVICES=loki sh "$install/install.sh" status loki > "$output" 2>&1; then fail '明确指定的 Loki 未运行仍通过'; fi
grep -Fq 'loki 未就绪' "$output" || fail '未指出指定的 Loki 未运行'
for required in picus postgres otel-collector; do
  if VERIFY_MISSING_SERVICES="$required loki" sh "$install/install.sh" status > "$output" 2>&1; then
    fail "可选源降级掩盖了 $required 故障"
  fi
done
if VERIFY_EXTRA_SERVICE=other sh "$install/install.sh" status > "$output" 2>&1; then fail '未知服务被视为可选'; fi
if VERIFY_NO_PLATFORM=1 sh "$install/install.sh" status > "$output" 2>&1; then fail '清单缺少平台服务仍通过'; fi
if VERIFY_CONFIG_ERROR=1 sh "$install/install.sh" status > "$output" 2>&1; then fail '读取服务清单失败仍通过'; fi
if VERIFY_PS_ERROR=1 sh "$install/install.sh" status > "$output" 2>&1; then fail '读取运行状态失败仍通过'; fi
printf '%s\n' '通过：仅整站可选观测源缺失允许降级，指定服务、必需服务和 Compose 错误仍阻断'

setup_install upgrade "$old_version"
sed -e 's/retention_period: 168h/retention_period: "720h" # Site retention/' \
  -e 's/retention_enabled: true/retention_enabled: false/' \
  -e 's|working_directory: /loki/compactor|working_directory: /loki/site-compactor|' \
  "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_READY=degraded VERIFY_MISSING_SERVICES=loki VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级失败'
fi
check_degraded loki
upgrade_events=$(printf '%s\n' 'lineage picus' load 'config compose-env' pg_dump 'decode dump' 'up --no-start' labels 'up -d')
assert_events "$upgrade_events"
sed -e 's/retention_period: 168h/retention_period: 720h/' -e 's/retention_enabled: true/retention_enabled: false/' \
  "$pkg/config/loki.yaml" > "$scenario/loki-expected.yaml"
diff -u "$scenario/loki-expected.yaml" "$scenario/loki-at-start.yaml" || fail '启动前应只迁移 Loki 的 720h 保留期和清理开关'
diff -u "$scenario/loki-expected.yaml" "$install/config/loki.yaml" || fail '升级后 Loki 配置与启动时不一致'
printf '%s\n' '通过：--data-dir 升级在启动前保留 Loki 的 720h 保留期和清理开关'

(
  setup_install upgrade-stopped-postgres "$old_version"
  : > "$VERIFY_IMAGES/postgres-stopped"
  cp -R "$install" "$scenario/before"
  for ids in '' "$(printf '%s\n' postgres-id other-id)"; do
    if VERIFY_PG_CONTAINERS="$ids" sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
      fail '未找到唯一原库容器时仍继续升级'
    fi
    grep -Fq '无法唯一确认' "$output" || fail '未说明原库容器缺失或不唯一'
    assert_events ''
    assert_unchanged
  done
  if VERIFY_DB_PROFILE='17|mismatch|0.8.7' sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
    fail '离线原库排序版本异常时仍继续升级'
  fi
  grep -Fq '排序版本' "$output" || fail '未从原容器读取数据库状态'
  assert_events "$(printf '%s\n' 'start postgres-id' 'lineage picus')"
  assert_unchanged
)
printf '%s\n' '通过：升级预检只按 ID 启动唯一的原库容器，不按镜像标签重建'

check_database_upgrade() (
  setup_install "upgrade-database-$1" "$old_version"
  export VERIFY_DB_PROFILE="$2"
  if [ "$1" != stale ]; then
    # Simulate an old moving tag under the site's mirror, not the package tag.
    sed 's|pgvector/pgvector:.*|pgvector/pgvector:pg17-legacy|' "$pkg/compose.yaml" > "$install/compose.yaml"
    VERIFY_OLD_PG_ID=$(printf 'sha256:%064d' 888)
    export VERIFY_OLD_PG_ID
  fi
  if sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    [ "$3" = ok ] || fail "放行了不兼容的 PostgreSQL：$1"
    # Recover an uncommitted switch while the original database is offline.
    : > "$VERIFY_IMAGES/postgres-stopped"
    printf '%s\n' switching picus picus_prev_old picus_restore_old > "$install/.restore-progress"
    printf '%s\n' picus_restore_old > "$VERIFY_IMAGES/scratch"
    sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1 || fail '兼容的异构建升级后无法回退'
    grep -Fxq 'start postgres-id' "$VERIFY_EVENTS" || fail '回退清理中断记录前未启动原库容器'
    grep -Fq 'pgvector/pgvector:pg17-legacy' "$install/compose.yaml" || fail '回退未还原原库镜像引用'
  else
    [ "$3" != ok ] && grep -Fq "$3" "$output" || fail "PostgreSQL 升级判断不符：$1"
    ! grep -Eq 'pg_dump|^up |^stop ' "$VERIFY_EVENTS" && [ "$(cat "$install/VERSION")" = "$old_version" ] ||
      fail '数据库兼容性拒绝晚于备份或切换'
  fi
)
check_database_upgrade stale '17|mismatch|0.8.7' '排序版本'
check_database_upgrade major '16|2.36|0.8.7' '主版本'
check_database_upgrade libc '17|2.41|0.8.7' '排序环境'
check_database_upgrade vector '17|2.36|1.0.0' 'vector 扩展版本'
check_database_upgrade compatible '17|2.36|0.8.7' ok
printf '%s\n' '通过：升级校验原库排序版本，镜像变化时核对版本、排序环境和已用扩展，兼容时允许升级回退'

setup_install upgrade-retention-only "$old_version"
sed 's/retention_period: 168h/retention_period: 720h/' "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '只调整 Loki 保留期时升级失败'
fi
grep -Fxq '  retention_period: 720h' "$install/config/loki.yaml" || fail '升级后应保留 Loki 的 720h 保留期'
for backup in "$install"/config.bak-*; do
  [ ! -e "$backup" ] || fail '只调整 Loki 保留期时不应另存 config.bak-*'
done
! grep -Fq '对照副本重新应用' "$output" || fail '只调整 Loki 保留期时不应提示重新应用配置'
printf '%s\n' '通过：只调整 Loki 保留期时升级无需另存配置副本'

setup_install upgrade-partial-loki "$old_version"
sed -e '/^  retention_period:/d' -e 's/retention_enabled: true/retention_enabled: false/' \
  "$pkg/config/loki.yaml" > "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '旧配置缺少 Loki 保留期时升级失败'
fi
sed 's/retention_enabled: true/retention_enabled: false/' "$pkg/config/loki.yaml" > "$scenario/loki-expected.yaml"
diff -u "$scenario/loki-expected.yaml" "$scenario/loki-at-start.yaml" || fail '缺少 Loki 保留期时应使用包内取值并保留清理开关'
grep -Fq '未能迁移 Loki 的 limits_config.retention_period，' "$output" || fail '升级结尾缺少保留期迁移提示'
printf '%s\n' '通过：缺失的 Loki 保留期沿用包内取值，其余设置照常迁移'

setup_install upgrade-no-loki "$old_version"
rm "$install/config/loki.yaml"
if ! VERIFY_LINEAGE=ok VERIFY_LOKI_AT_START="$scenario/loki-at-start.yaml" \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '旧安装没有 loki.yaml 时升级失败'
fi
grep -Fq 'Loki 将启用 7 天日志保留，更早的日志会在首次清理时删除；如需更长，先修改安装包里的 config/loki.yaml 再执行升级' "$output" ||
  fail '旧安装没有 loki.yaml 时 --yes 升级仍应提示默认保留规则'
diff -u "$pkg/config/loki.yaml" "$scenario/loki-at-start.yaml" || fail '旧安装没有 loki.yaml 时应使用包内配置'
printf '%s\n' '通过：没有 loki.yaml 的旧安装在 --yes 升级时仍提示 7 天保留规则'

# An earlier build of the same version still tagged under the registry's name: the package's image must
# replace it, so the binary that checked the configuration is the one Compose starts.
setup_install upgrade-stale-tag "$old_version"
printf '%s\n' sha256:stale > "$VERIFY_IMAGES/tags/$(printf '%s' "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" | tr '/:' '__')"
printf '%s\n' sha256:stale >> "$VERIFY_IMAGES/ids"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '本机留有同版本旧镜像标签时升级失败'
fi
[ "$(tag_id "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION")" = "$VERIFY_PACKAGE_ID" ] || fail '升级没有把仓库名标签指向发布包里的镜像'
grep -Fq "$VERIFY_PACKAGE_ID" "$output" || fail '升级没有报告所用平台镜像的 ID'
printf '%s\n' '通过：本机同版本旧镜像标签被发布包镜像替换'

# A reinstall of the same version with another build is refused before anything changes: the tags go back to
# the installed build, so a later rollback could still tell the two apart.
setup_install reinstall-other-build "$VERIFY_VERSION"
cp -R "$install" "$scenario/before"
if VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '同版本、不同镜像的重装应被拒绝'
fi
grep -Fq "同版本 $VERIFY_VERSION 的这次构建（$VERIFY_PACKAGE_ID）与已安装的（sha256:installed）不同" "$output" ||
  fail '同版本不同镜像的拒绝缺少说明'
grep -Fq '请用新的版本号' "$output" || fail '同版本不同镜像的拒绝没有给出处理办法'
assert_unchanged
assert_tags "$VERIFY_VERSION" sha256:installed
assert_events "$(printf '%s\n' 'lineage picus' load)"
printf '%s\n' '通过：同版本、不同镜像的重装在改动之前被拒绝，标签改回已安装的构建'

setup_install reinstall-same-build "$VERIFY_VERSION" "$VERIFY_PACKAGE_ID"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '同版本、同一镜像的重装失败'
fi
assert_events "$upgrade_events"
assert_package_record
[ "$(cat "$install/previous/IMAGE_ID")" = "$VERIFY_PACKAGE_ID" ] || fail '重装没有在 previous/ 记下运行中的镜像 ID'
assert_tags "$VERIFY_VERSION" "$VERIFY_PACKAGE_ID"
printf '%s\n' '通过：同版本、同一镜像的重装照常完成'

upgrade_then() {  # upgrade_then <scenario name>: an upgrade from the old version, then its tags pointed elsewhere
  setup_install "$1" "$old_version"
  if [ "$1" = rollback-image ]; then
    printf '%040d\n' 456 > "$install/BUILD_COMMIT"
    printf 'sha256:%064d\n' 789 > "$install/PACKAGE_MANIFEST_DIGEST"
    cp "$install/BUILD_COMMIT" "$install/PACKAGE_MANIFEST_DIGEST" "$scenario/"
    mkdir -p "$VERIFY_DATA_ROOT/picus/skills/existing"
    printf '%s\n' 'old skill content' > "$VERIFY_DATA_ROOT/picus/skills/existing/SKILL.md"
    cp -R "$VERIFY_DATA_ROOT/picus" "$scenario/old-data"
  fi
  if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    fail '升级失败'
  fi
  [ "$(cat "$install/previous/IMAGE_ID")" = sha256:installed ] || fail '升级没有在 previous/ 记下升级前运行的镜像 ID'
  # The old version's tags no longer name the build that ran before the upgrade.
  printf '%s\n' sha256:other >> "$VERIFY_IMAGES/ids"
  for t in "picus/picus:$old_version" "${VERIFY_REGISTRY}picus/picus:$old_version"; do
    printf '%s\n' sha256:other > "$VERIFY_IMAGES/tags/$(printf '%s' "$t" | tr '/:' '__')"
  done
  : > "$VERIFY_EVENTS"
}

# Keep a separate Docker trace so the check cannot hide a write behind a successful rollback later.
rollback_check() {
  expected=$1
  shift
  snapshot=$(mktemp -d "$scenario/check.XXXXXX")
  cp -R "$install" "$snapshot/before"
  # A lock created and removed within this invocation would escape the final diff.
  printf '%s\n' '#!/bin/sh' ': > "$VERIFY_LOG.mkdir"' 'exit 1' > "$snapshot/mkdir"
  chmod 755 "$snapshot/mkdir"
  rc=0
  PATH="$snapshot:$PATH" VERIFY_LOG="$snapshot/docker.log" \
    sh "$pkg/install.sh" rollback-check --dir "$install" "$@" > "$output" 2>&1 || rc=$?
  [ ! -e "$snapshot/docker.log.mkdir" ] || fail '回退预检尝试创建目录或获取恢复锁'
  diff -r "$snapshot/before" "$install" || fail '回退预检更改了安装目录'
  if [ -s "$snapshot/docker.log" ]; then
    awk -F '\t' -v dep="$VERIFY_DEP_ID" -v reg="$VERIFY_REGISTRY" '
      NF != 6 || $1 != "docker" || $2 != "image" || $3 != "inspect" || $4 != "-f" {exit 1}
      $5 == "{{.Id}}" && $6 == "sha256:installed" {next}
      $5 == "{{.Os}}/{{.Architecture}} {{.Id}}" && ($6 == dep || index($6, reg) == 1) {next}
      {exit 1}' "$snapshot/docker.log" ||
      fail '回退预检调用了原镜像检查以外的 Docker 命令'
  fi
  [ "$rc" = "$expected" ] || fail "回退预检退出码 $rc，预期 $expected"
  if [ "$rc" = 0 ]; then
    [ -s "$snapshot/docker.log" ] && grep -Fq 'sha256:installed' "$output" || fail '预检未确认旧镜像 ID'
    grep -Fq "$old_version" "$output" && grep -Fq "$VERIFY_VERSION" "$output" || fail '预检未列出回退版本'
  fi
  ! grep -Eq 'fake-password|已回退到' "$output" || fail '预检输出配置内容或误报回退完成'
}

upgrade_then rollback-image
assert_package_record
pre_upgrade=$(cat "$install/previous/BACKUP")
for field in BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
  cmp "$scenario/$field" "$install/previous/$field" && cmp "$scenario/$field" "$pre_upgrade/$field" ||
    fail "升级快照或升级备份未保留原 $field"
done
[ -s "$install/previous/BACKUP.sha256" ] || fail '升级未保存回退校验清单'
[ -s "$pre_upgrade/DEPENDENCY_IMAGES" ] || fail '升级未保存旧站实际使用的依赖镜像'
VERIFY_DEP_GONE=1 rollback_check 1
rollback_check 0
grep -Fq '内置' "$output" && grep -Fq 'SHA-256' "$output" || fail '未说明内置库和备份校验结果'
rollback_check 2 --yes
mv "$install/.compose.env" "$scenario/current.env"
rollback_check 1
mv "$scenario/current.env" "$install/.compose.env"
printf 'changed' >> "$install/previous/application.yaml"
rollback_check 1
cp "$pre_upgrade/application.yaml" "$install/previous/application.yaml"
mkdir "$install/.restore.lock"
rollback_check 1
rmdir "$install/.restore.lock"
printf '%s\n' switching > "$install/.restore-progress"
rollback_check 1
rm "$install/.restore-progress"
printf '%s\n' unknown > "$install/previous/IMAGE_ID"
rollback_check 1
printf '%s\n' sha256:installed > "$install/previous/IMAGE_ID"
: > "$install/previous/EXTERNAL_DATABASE"
rollback_check 1
rm "$install/previous/EXTERNAL_DATABASE"
printf '%s\n' '通过：只读预检核对原镜像和备份，拒绝恢复锁、恢复记录、未知镜像和矛盾的库标记'
reject_damaged_backup() {
  if sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
    fail "回退未拒绝$1"
  fi
  assert_events ''
  [ -d "$install/previous" ] && [ "$(cat "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '拒绝回退后现场发生变化'
}
# Only the configured image is required. If it is missing, refuse before any
# restore work even when a convenient unprefixed tag still exists.
configured_tag=$VERIFY_IMAGES/tags/$(printf '%s' "${VERIFY_REGISTRY}picus/picus:$VERIFY_VERSION" | tr '/:' '__')
mv "$configured_tag" "$scenario/current-image"
rollback_check 1
reject_damaged_backup '缺失的当前站点镜像'
mv "$scenario/current-image" "$configured_tag"
rm "$VERIFY_IMAGES/tags/$(printf '%s' "picus/picus:$VERIFY_VERSION" | tr '/:' '__')"
rollback_check 0
printf '%s\n' switching picus picus_prev_old picus_restore_old > "$install/.restore-progress"
printf '%s\n' picus_restore_old > "$VERIFY_IMAGES/scratch"
VERIFY_DATABASE_ID=123 reject_damaged_backup '中断切换后连接到的另一套数据库'
grep -Fq '身份与数据盘不符' "$output" && [ -f "$VERIFY_IMAGES/scratch" ] && [ -f "$install/.restore-progress" ] ||
  fail '确认运行中的原库身份前不得清理临时库或恢复进度'
rm "$VERIFY_IMAGES/scratch" "$install/.restore-progress"
cp "$pkg/BUILD_COMMIT" "$install/previous/BUILD_COMMIT"
rollback_check 1
reject_damaged_backup '被替换的构建提交'
cp "$pre_upgrade/BUILD_COMMIT" "$install/previous/BUILD_COMMIT"
cp "$pre_upgrade/db.dump" "$scenario/good.dump"
printf 'corrupt' >> "$pre_upgrade/db.dump"
rollback_check 1
reject_damaged_backup '损坏的数据库备份'
cp "$scenario/good.dump" "$pre_upgrade/db.dump"
mv "$install/previous/BACKUP.sha256" "$scenario/saved.sha256"
rollback_check 1
reject_damaged_backup '缺少校验清单的新版备份'
mv "$scenario/saved.sha256" "$install/previous/BACKUP.sha256"
printf 'extra' > "$pre_upgrade/catalog.d/untracked.yaml"
rollback_check 1
reject_damaged_backup '备份目录多出的规则'
rm "$pre_upgrade/catalog.d/untracked.yaml"
cp "$install/application.yaml" "$scenario/current.yaml"
sed '/^database:/a\  host: external.invalid' "$scenario/current.yaml" > "$install/application.yaml"
rollback_check 0
grep -Fq 'application.yaml' "$output" || fail '预检未提醒现场配置变化'
reject_damaged_backup '未应用的数据库配置'
cp "$install/application.yaml" "$VERIFY_IMAGES/applied.yaml"
reject_damaged_backup '数据库类型不一致'
cp "$scenario/current.yaml" "$install/application.yaml"
cp "$scenario/current.yaml" "$VERIFY_IMAGES/applied.yaml"
printf '%s\n' '通过：回退前检查摘要、文件集合和内外置库兼容性，拒绝后可修复并重试'
mkdir -p "$VERIFY_DATA_ROOT/picus/skills/added"
printf '%s\n' 'new skill content' > "$VERIFY_DATA_ROOT/picus/skills/existing/SKILL.md"
printf '%s\n' 'extra file' > "$VERIFY_DATA_ROOT/picus/skills/existing/extra"
printf '%s\n' 'added skill content' > "$VERIFY_DATA_ROOT/picus/skills/added/SKILL.md"
printf '%s\n' 'top-level file' > "$VERIFY_DATA_ROOT/picus/skills/local.txt"
printf '%s\n' 'other data' > "$VERIFY_DATA_ROOT/picus/unrelated"
if ! sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '回退失败'
fi
diff -r "$scenario/old-data/skills" "$VERIFY_DATA_ROOT/picus/skills" || fail '回退后技能目录与备份不同'
set -- "$VERIFY_DATA_ROOT/picus"/skills.bak-*
[ "$#" -eq 1 ] && [ "$(cat "$1/added/SKILL.md")" = 'added skill content' ] || fail '升级后新增的技能没有留存'
[ ! -e "$1/local.txt" ] && [ ! -e "$1/existing" ] || fail '误将顶层普通文件或原有技能留存'
grep -Fq "${1##*/}" "$output" || fail '回退没有提示技能留存目录'
grep -Fq '顶层普通文件不另行留存' "$output" || fail '回退没有提示顶层普通文件的处理方式'
[ -f "$VERIFY_DATA_ROOT/picus/unrelated" ] || fail '回退误删其他平台数据'
assert_tags "$old_version" sha256:installed
[ "$(cat "$VERIFY_IMAGES/container")" = sha256:installed ] || fail '回退后 picus 容器没有运行升级前的镜像'
[ "$(cat "$install/VERSION")" = "$old_version" ] || fail '回退后安装版本不对'
for field in BUILD_COMMIT PACKAGE_MANIFEST_DIGEST; do
  cmp "$scenario/$field" "$install/$field" || fail "回退未恢复原 $field"
done
[ ! -e "$install/previous" ] || fail '回退成功后 previous/ 没有清掉'
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '回退没有启动平台'
grep -Fq '{{.Image}}' "$VERIFY_LOG" || fail '回退没有核对启动后容器的镜像 ID'
grep -Fxq 'reconcile restore' "$VERIFY_EVENTS" || fail '回退没有在启动旧版前核对写操作'
[ ! -e "$VERIFY_IMAGES/retained" ] || fail '回退成功后没有清理原库'
printf '%s\n' '通过：回退把标签指回升级前的镜像 ID 并核对运行的容器'

setup_install backup-target "$old_version"
cp "$install/application.yaml" "$scenario/internal.yaml"
sed '/^database:/a\  host: external.invalid' "$scenario/internal.yaml" > "$scenario/external.yaml"
old_dump=$install/backups/picus-backup-20000101-000000
old_external=$install/backups/picus-backup-20000102-000000
protected=$install/backups/picus-backup-20000103-000000
broken=$install/backups/picus-backup-20000104-000000
mkdir -p "$old_dump" "$install/previous"
cp "$install/application.yaml" "$install/VERSION" "$old_dump/"
printf '%s\n' 'fake pg_dump' > "$old_dump/db.dump"
tar -C "$VERIFY_DATA_ROOT/picus" -cf "$old_dump/picus-data.tar" .
cp -R "$old_dump" "$protected"
printf '%s\n' "$protected" > "$install/previous/BACKUP"
cp "$protected/application.yaml" "$install/previous/application.yaml"
cp -R "$old_dump" "$broken"
printf 'corrupt' > "$broken/db.dump"
mkdir "$old_external"
cp "$old_dump/VERSION" "$old_dump/picus-data.tar" "$old_external/"
cp "$scenario/external.yaml" "$old_external/application.yaml"
: > "$old_external/EXTERNAL_DATABASE"
for direction in internal-external external-internal unknown-status missing; do
  VERIFY_PS_ERROR=""
  case $direction in
    internal-external) cp "$scenario/external.yaml" "$install/application.yaml" ;;
    external-internal)
      cp "$scenario/external.yaml" "$VERIFY_IMAGES/applied.yaml"
      cp "$scenario/internal.yaml" "$install/application.yaml" ;;
    unknown-status)
      cp "$scenario/internal.yaml" "$VERIFY_IMAGES/applied.yaml"
      VERIFY_PS_ERROR=1 ;;
    missing) rm "$VERIFY_IMAGES/applied.yaml" ;;
  esac
  cp -R "$install" "$scenario/before-$direction"
  for action in backup upgrade; do
    case $action in
      backup) set -- "$install/install.sh" backup --keep 1 ;;
      upgrade) set -- "$pkg/install.sh" upgrade --dir "$install" --yes ;;
    esac
    if VERIFY_PS_ERROR=$VERIFY_PS_ERROR sh "$@" > "$output" 2>&1; then fail "$direction 仍执行了 $action"; fi
    grep -Fq 'apply' "$output" && ! grep -Eq 'fake-password|external.invalid' "$output" ||
      fail "$action 未提示如何处理配置差异，或输出了配置值"
    diff -r "$scenario/before-$direction" "$install" || fail "$direction 拒绝 $action 后修改了现场"
    assert_events ''
  done
done
printf '%s\n' '通过：内外库双向漂移或生效副本不可读时，备份与升级保留全部原文件'
cp "$scenario/internal.yaml" "$VERIFY_IMAGES/applied.yaml"
if VERIFY_BAD_DUMP=1 sh "$install/install.sh" backup --keep 1 > "$output" 2>&1; then
  fail '普通备份没有拒绝目录可读但数据截断的转储'
fi
assert_events "$(printf '%s\n' pg_dump 'decode dump')"
set -- "$install"/backups/picus-backup-*
[ "$#" = 5 ] && [ -s "$5/db.dump" ] && [ ! -e "$5/VERSION" ] || fail '损坏转储仍有完成标记或原备份已丢失'
mv "$5" "$install/backups/picus-backup-20000105-000000"
mkdir "$scenario/retention"
cp -R "$old_dump" "$scenario/retention/"
if VERIFY_TRUNCATE_FRESH="$scenario/retention" sh "$install/install.sh" backup --to "$scenario/retention" --keep 1 > "$output" 2>&1; then
  fail '轮转检查期间新转储被截断仍报告成功'
fi
set -- "$scenario"/retention/picus-backup-*/db.dump
[ "$#" = 2 ] && cmp -s "$1" "$old_dump/db.dump" && [ "$(cat "$2")" = cut ] ||
  fail '未触发轮转中的转储截断或最后一份可用转储丢失'
printf '%s\n' '通过：仅目录可读的新转储不能完成备份，轮转期间新转储遭截断也保留原转储'
if VERIFY_EDIT_CONFIG="$scenario/external.yaml" sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
  fail '备份过程中配置改变后仍完成升级'
fi
cmp -s "$scenario/external.yaml" "$install/application.yaml" && cmp -s "$scenario/internal.yaml" "$install/previous/application.yaml" &&
  [ "$(cat "$install/previous/BACKUP")" = "$protected" ] && [ -s "$old_dump/db.dump" ] ||
  fail '未触发备份中途变更或失败后丢失了原备份、配置和回退点'
cp "$scenario/internal.yaml" "$install/application.yaml"
VERIFY_STOPPED=1 sh "$install/install.sh" backup --keep 1 > "$output" 2>&1 || fail '平台已停时应从配置卷核对目标并完成备份'
[ ! -e "$old_dump" ] && [ -f "$old_external/EXTERNAL_DATABASE" ] && [ -s "$protected/db.dump" ] && [ -f "$broken/db.dump" ] ||
  fail '内置库轮转没有区分有效转储、外置库、回退点或损坏备份'
set -- "$install"/backups/picus-backup-*/VERSION
[ "$#" = 4 ] && [ -s "${4%/*}/db.dump" ] && [ ! -e "${4%/*}/EXTERNAL_DATABASE" ] || fail '缺少内置库完整备份或失败目录有完成标记'
printf '%s\n' '通过：备份中途漂移和转储损坏不覆盖回退点，平台停机时只轮转可读的同类备份'

setup_install restore-config "$VERIFY_VERSION"
mkdir "$scenario/backup"
printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
sed '/^database:/a\  host: external.invalid' "$install/application.yaml" > "$VERIFY_IMAGES/applied.yaml"
cp -R "$install" "$scenario/before"
for state in running removed unknown; do
  volume_error=""
  case $state in
    removed) rm "$VERIFY_IMAGES/container" ;;
    unknown) volume_error=1 ;;
  esac
  if VERIFY_VOLUME_ERROR=$volume_error sh "$install/install.sh" restore "$scenario/backup" --yes --no-safety-backup > "$output" 2>&1; then
    fail "恢复未拒绝外库漂移或配置卷状态不明：$state"
  fi
  assert_events ''
  assert_unchanged
done
rm "$VERIFY_IMAGES/applied.yaml"
sh "$install/install.sh" restore "$scenario/backup" --yes --no-safety-backup --wait-timeout 1 > "$output" 2>&1 ||
  fail '全损恢复时没有原容器与配置卷，仍应按本地配置恢复内置库'
grep -Fxq 'switch database' "$VERIFY_EVENTS" || fail '全损恢复未完成数据库切换'
printf '%s\n' '通过：恢复拒绝外库漂移或配置卷状态不明，确认容器和配置卷全损后仍可恢复'

setup_install upgrade-external-db "$old_version"
last_dump=$install/backups/picus-backup-20000102-000000
mkdir -p "$last_dump"
cp "$install/application.yaml" "$install/VERSION" "$last_dump/"
printf '%s\n' 'fake pg_dump' > "$last_dump/db.dump"
tar -C "$VERIFY_DATA_ROOT/picus" -cf "$last_dump/picus-data.tar" .
awk '{ print } /^database:$/ { print "  host: db.example.invalid" }' "$install/application.yaml" > "$scenario/external.yaml"
cp "$scenario/external.yaml" "$install/application.yaml"
cp "$scenario/external.yaml" "$VERIFY_IMAGES/applied.yaml"
old_backup=$install/backups/picus-backup-20000101-000000
mkdir -p "$old_backup"
cp "$install/application.yaml" "$old_backup/"
tar -C "$VERIFY_DATA_ROOT/picus" -cf "$old_backup/picus-data.tar" .
: > "$old_backup/EXTERNAL_DATABASE"
printf '%s\n' "$old_version" > "$old_backup/VERSION"
sh "$install/install.sh" backup --keep 1 > "$output" 2>&1 || fail '外置 PostgreSQL 平台备份失败'
grep -Fq '另行备份数据库' "$output" || fail '外置库备份缺少说明'
[ ! -e "$old_backup" ] || fail '轮转没有计入完整的外置库平台备份'
[ -s "$last_dump/db.dump" ] || fail '外置库平台备份挤掉了最后一份内置库转储'
set -- "$install"/backups/picus-backup-*/EXTERNAL_DATABASE
[ "$#" -eq 1 ] && [ -s "${1%/*}/picus-data.tar" ] && [ -d "${1%/*}/catalog.d" ] && [ ! -e "${1%/*}/db.dump" ] ||
  fail '外置库备份应包含平台数据卷和 catalog.d，且没有 db.dump'
assert_events ''
printf '%s\n' '通过：外置 PostgreSQL 的独立备份保存平台数据并参与轮转'

upgrades=$install/backups/upgrade
mkdir "$upgrades"
for day in 01 02 03 04 05 06 07; do
  older=$upgrades/picus-backup-200002$day-000000
  case $day in
    06) cp -R "$last_dump" "$older" ;;
    07) mkdir "$older" ;;
    *) cp -R "${1%/*}" "$older" ;;
  esac
  printf '%s\n' 99999999 > "$older/UPGRADE"
done
mkdir "$install/previous" "$scenario/inject"
printf '%s\n' "$upgrades/picus-backup-20000205-000000" > "$install/previous/BACKUP"
cp -R "$upgrades" "$scenario/upgrades-before"
cp -R "$install/previous" "$scenario/previous-before"
# Truncate the already checked external backup only when scanning an older one.
cat > "$scenario/inject/tar" <<'TAR'
#!/bin/sh
set -eu
if [ "$1" = -tf ] && [ "$2" = "$VERIFY_UPGRADES/picus-backup-20000201-000000/picus-data.tar" ]; then
  (
    set -- "$VERIFY_UPGRADES"/picus-backup-*/picus-data.tar
    [ "$#" = 7 ] || exit 1
    printf cut > "$7"
  )
fi
exec "$VERIFY_REAL_TAR" "$@"
TAR
chmod 755 "$scenario/inject/tar"
real_tar=$(command -v tar)
if PATH="$scenario/inject:$PATH" VERIFY_REAL_TAR=$real_tar VERIFY_UPGRADES=$upgrades \
  sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '轮转期间新数据卷归档被截断仍完成外置库升级'
fi
set -- "$upgrades"/picus-backup-*/picus-data.tar
[ "$#" = 7 ] && [ -s "$7" ] && [ "$(cat "$7")" = cut ] || fail '未触发数据卷归档的非空截断'
mv "${7%/*}" "$scenario/rejected-backup"
diff -r "$scenario/upgrades-before" "$upgrades" && diff -r "$scenario/previous-before" "$install/previous" &&
  [ "$(cat "$install/VERSION")" = "$old_version" ] || fail '归档截断后旧备份、回退点或安装版本发生变化'
printf '%s\n' '通过：外置库升级轮转期间数据卷归档被截断但非空，仍保留旧备份和回退点'
: > "$VERIFY_EVENTS"
if ! VERIFY_LINEAGE=foreign sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '外置 PostgreSQL 升级失败'
fi
[ ! -e "$upgrades/picus-backup-20000201-000000" ] && [ -f "$upgrades/picus-backup-20000202-000000/EXTERNAL_DATABASE" ] &&
  [ -s "$upgrades/picus-backup-20000206-000000/db.dump" ] && [ -f "$upgrades/picus-backup-20000207-000000/UPGRADE" ] ||
  fail '升级轮转没有按同类保留 5 份，或误删了内置库转储和中断目录'
grep -Fq '数据库为外置，升级前请自行备份；本次升级无法自动回退数据库' "$output" || fail '外置库升级缺少备份提醒'
grep -Fq '它会还原平台数据卷和旧版本文件' "$output" || fail '外置库升级缺少数据卷回退说明'
! grep -Eq 'lineage|pg_dump' "$VERIFY_EVENTS" || fail '外置库升级操作了内置库'
external_backup=$(cat "$install/previous/BACKUP")
assert_package_record
[ -s "$external_backup/picus-data.tar" ] && [ ! -e "$external_backup/db.dump" ] || fail '外置库升级没有正确保存数据卷'
: > "$VERIFY_EVENTS"
rollback_check 0
grep -Fq '外置' "$output" && grep -Fq '自行' "$output" || fail '外置库未提示单独恢复'
cp -R "$install" "$scenario/before"
restore_id=00000000-0000-4000-8000-000000000001
if PICUS_RESTORE_ID='' sh "$install/install.sh" rollback --yes > "$output" 2>&1; then fail '外库无恢复编号仍回退'; fi
grep -Fq -- '--prepare-restore=' "$output" && grep -Fq 'PICUS_RESTORE_ID' "$output" ||
  fail '外库未提示先建立恢复标记并传入恢复编号'
assert_events ''
assert_unchanged
if PICUS_RESTORE_ID=$restore_id sh "$install/install.sh" rollback --yes > "$output" 2>&1; then fail '外库平台尚在运行时仍回退'; fi
assert_events ''
assert_unchanged
rm "$VERIFY_IMAGES/container"
printf '%s\n' "$restore_id" > "$VERIFY_IMAGES/external-id"
if PICUS_RESTORE_ID=00000000-0000-4000-8000-000000000002 sh "$install/install.sh" rollback --yes > "$output" 2>&1; then
  fail '外库恢复编号错误仍回退'
fi
assert_events 'confirm external restore'
assert_unchanged
printf '%s\n' '通过：外库未停机、无编号或编号错误时不还原文件、不启动旧版本'
: > "$VERIFY_EVENTS"
if ! PICUS_RESTORE_ID=$restore_id sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '外置 PostgreSQL 平台回退失败'
fi
[ "$(head -n 1 "$VERIFY_EVENTS")" = 'confirm external restore' ] || fail '外库未在替换数据、启动旧版本之前确认恢复编号'
grep -Fq 'rollback 不会恢复数据库' "$output" || fail '外置库回退缺少数据库说明'
grep -Fq '还原平台数据卷' "$output" || fail '外置库回退缺少数据卷说明'
! grep -Eq 'pg_restore|pg_dump|switch database' "$VERIFY_EVENTS" || fail '外置库回退操作了内置库'
grep -Fxq 'restore /data' "$VERIFY_EVENTS" || fail '外置库回退没有还原数据卷'
[ "$(cat "$install/VERSION")" = "$old_version" ] || fail '外置库回退未恢复旧版本'
[ ! -e "$install/BUILD_COMMIT" ] && [ ! -e "$install/PACKAGE_MANIFEST_DIGEST" ] || fail '回退到旧包后仍残留新包构建记录'
printf '%s\n' '通过：外置 PostgreSQL 升级保存平台数据，回退还原数据卷和版本文件'

upgrade_then rollback-image-gone
grep -Fxv sha256:installed "$VERIFY_IMAGES/ids" > "$scenario/ids" || true
mv "$scenario/ids" "$VERIFY_IMAGES/ids"
rollback_check 1
cp -R "$install" "$scenario/before"
if sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '升级前的镜像不在本机时回退应被拒绝'
fi
grep -Fq '升级前运行的平台镜像 sha256:installed 已不在本机' "$output" || fail '回退缺少镜像不在本机的说明'
assert_unchanged
assert_events ''
assert_tags "$old_version" sha256:other
printf '%s\n' '通过：升级前的镜像已不在本机时，回退在改动之前被拒绝'

upgrade_then rollback-image-mismatch
if VERIFY_KEEP_CONTAINER=1 sh "$install/install.sh" rollback --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '启动后容器镜像不符时回退应报失败'
fi
grep -Fq '回退失败：' "$output" || fail '容器镜像不符时缺少回退失败说明'
grep -Fq "$VERIFY_PACKAGE_ID" "$output" || fail '回退失败说明没有列出实际运行的镜像'
! grep -Fq '已回退到' "$output" || fail '容器镜像不符时仍报告回退成功'
[ -d "$install/previous" ] || fail '回退失败后 previous/ 不应被删掉'
[ -f "$VERIFY_IMAGES/retained" ] || fail '回退未验证通过却删除了原库'
[ "$(head -n 1 "$install/.restore-progress")" = switched ] || fail '回退未通过时没有保留切换进度'
grep -Fq '确认平台和当前库正常后，可执行以下命令收尾' "$output" || fail '回退未通过时没有收尾说明'
if sh "$install/install.sh" rollback --yes > "$output" 2>&1; then fail '已切换时应暂停新回退'; fi
grep -Fq '继续：' "$output" && grep -Fq '复原：' "$output" || fail '已切换时缺少继续或复原指引'
printf '%s\n' '通过：启动后容器镜像与升级前不符时，回退报失败'

for missing in container image; do
  setup_install "upgrade-no-$missing" "$old_version"
  if [ "$missing" = container ]; then rm "$VERIFY_IMAGES/container"; else : > "$VERIFY_IMAGES/ids"; fi
  cp -R "$install" "$scenario/before"
  if VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
    fail "原容器或镜像不可用时不应升级：$missing"
  fi
  grep -Fq '镜像' "$output" || fail '缺少恢复原镜像提示'
  assert_unchanged
  assert_events ''
done
printf '%s\n' '通过：原容器或镜像不可用时升级在加载新镜像前停止'

setup_install invalid-dump "$old_version"
mkdir "$install/previous"
printf 'existing' > "$install/previous/sentinel"
if VERIFY_BAD_DUMP=1 VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
  fail 'pg_restore 无法读取升级备份时仍完成升级'
fi
grep -Fxq 'decode dump' "$VERIFY_EVENTS" || fail '未完整解码升级转储'
[ "$(cat "$install/previous/sentinel")" = existing ] && [ "$(cat "$install/VERSION")" = "$old_version" ] ||
  fail '备份验证失败破坏了上次回退点'
printf '%s\n' '通过：备份不可解析时保留当前版本和已有回退点'

setup_install upgrade-rotation "$old_version"
old_point=$install/backups/upgrade/picus-backup-20000101-000000
mkdir -p "$old_point" "$install/previous"
cp "$install/application.yaml" "$install/VERSION" "$old_point/"
printf '%s\n' 'fake pg_dump' > "$old_point/db.dump"
printf '%s\n' 99999999 > "$old_point/UPGRADE"
tar -C "$VERIFY_DATA_ROOT/picus" -cf "$old_point/picus-data.tar" .
printf '%s\n' "$old_point" > "$install/previous/BACKUP"
if VERIFY_TRUNCATE_FRESH="$install/backups/upgrade" sh "$pkg/install.sh" upgrade --dir "$install" --yes > "$output" 2>&1; then
  fail '核对旧升级备份时新转储被截断仍完成升级'
fi
set -- "$install"/backups/upgrade/picus-backup-*/db.dump
[ "$#" = 2 ] && [ "$(cat "$1")" = 'fake pg_dump' ] && [ "$(cat "$2")" = cut ] &&
  [ "$(cat "$install/previous/BACKUP")" = "$old_point" ] && [ "$(cat "$install/VERSION")" = "$old_version" ] ||
  fail '未触发升级轮转截断或损坏了上次回退点'
printf '%s\n' '通过：轮转期间升级转储被截断时，旧回退点和备份仍然有效'

reject_upgrade() {  # reject_upgrade <scenario name> <installed version> <description>
  setup_install "$1" "$2"
  cp -R "$install" "$scenario/before"
  if VERIFY_LINEAGE=foreign sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
    fail "$3 应拒绝旧开发库"
  fi
  grep -Fq '数据库不是 Picus v0.1.0 基线建立的' "$output" || fail "$3 缺少谱系拒绝说明"
  assert_unchanged
  assert_events 'lineage picus'
  printf '%s\n' "通过：$3 拒绝旧开发库"
}

reject_upgrade upgrade-foreign "$old_version" '升级'
reject_upgrade reinstall-foreign "$VERIFY_VERSION" '同版本重装'

restore_events="$(printf '%s\n' 'pg_restore -l' 'createdb picus_restore' \
  'pg_restore picus_restore' 'lineage picus_restore' 'dropdb picus_restore')"

reject_restore() {  # reject_restore <scenario name> <lineage of the backup> <expected message> <description>
  setup_install "$1" "$VERIFY_VERSION"
  mkdir "$scenario/backup"
  printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
  cp -R "$install" "$scenario/before"
  if VERIFY_RESTORE_LINEAGE=$2 sh "$install/install.sh" restore "$scenario/backup" --no-safety-backup --yes > "$output" 2>&1; then
    fail "恢复应拒绝$4"
  fi
  grep -Fq "$3" "$output" || fail "恢复缺少拒绝说明：$4"
  assert_unchanged
  assert_events "$restore_events"
  printf '%s\n' "通过：恢复拒绝$4并清理临时库"
}

reject_restore restore-foreign foreign '数据库不是 Picus v0.1.0 基线建立的' '旧开发库备份'
reject_restore restore-empty empty '备份里没有已初始化的 Picus 数据库' '空数据库备份'

setup_restore() {
  setup_install "$1" "$VERIFY_VERSION"
  mkdir "$scenario/backup"
  printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
  printf '%s\n' "$VERIFY_VERSION" > "$scenario/backup/VERSION"
}

restore_fixture() {
  sh "$install/install.sh" restore "$scenario/backup" --no-safety-backup --yes --wait-timeout 1
}

setup_restore restore-overlap
VERIFY_PAUSE_RESTORE=1 restore_fixture > "$output" 2>&1 &
first_restore=$!
attempts=0
until [ -f "$VERIFY_IMAGES/restore-paused" ]; do
  attempts=$((attempts + 1))
  [ "$attempts" -lt 20 ] || fail '第一次恢复没有到达临时库导入步骤'
  sleep 1
done
if restore_fixture > "$scenario/overlap.out" 2>&1; then fail '第二次恢复应被互斥锁拦下'; fi
grep -Fq '无法取得恢复锁' "$scenario/overlap.out" || fail '同时恢复缺少互斥提示'
if sh "$install/install.sh" rollback --yes > "$scenario/overlap.out" 2>&1; then fail '回退应与恢复互斥'; fi
grep -Fq '无法取得恢复锁' "$scenario/overlap.out" || fail '同时回退缺少互斥提示'
: > "$VERIFY_IMAGES/restore-release"
wait "$first_restore" || fail '第一次恢复失败'
assert_events "$(printf '%s\n' 'pg_restore -l' 'createdb picus_restore' 'pg_restore picus_restore' 'lineage picus_restore' \
  'count rows' 'restore marker' 'stop picus' 'switch database' 'up --no-start' labels 'up -d' 'dropdb picus_prev')"
[ ! -e "$install/.restore.lock" ] && [ ! -e "$install/.restore-progress" ] || fail '恢复成功后没有清理锁或进度'
printf '%s\n' '通过：恢复写入启动标记，拦截并发恢复和回退，健康后才清理原库'

setup_restore restore-hup
exit_code=0
VERIFY_HUP_RESTORE=1 restore_fixture > "$output" 2>&1 || exit_code=$?
[ "$exit_code" -eq 129 ] || fail '恢复收到 HUP 后应以 129 退出'
[ ! -e "$install/.restore.lock" ] && [ ! -e "$VERIFY_IMAGES/scratch" ] || fail 'HUP 后未清理恢复锁或临时库'
printf '%s\n' '通过：恢复导入阶段收到 HUP 后释放锁并清理临时库'

setup_restore restore-interrupted-before
if VERIFY_SWAP_INTERRUPTED=before restore_fixture > "$output" 2>&1; then fail '切换事务中断应报失败'; fi
[ "$(head -n 1 "$install/.restore-progress")" = switching ] || fail '中断前没有记录进度'
[ ! -e "$VERIFY_IMAGES/retained" ] || fail '事务未提交就改名了原库'
grep -Fq "sh '$install/install.sh' start" "$output" || fail '切换未提交时缺少恢复平台的命令'
restore_fixture > "$output" 2>&1 || fail '事务未提交时恢复应能重试'
grep -Fq '上次数据库切换未提交，正式库 picus 仍在' "$output" || fail '没有识别未提交的切换'
printf '%s\n' '通过：切换事务未提交时，恢复重试会识别并清理前次临时库'

setup_restore restore-interrupted-after
if VERIFY_SWAP_INTERRUPTED=after restore_fixture > "$output" 2>&1; then fail '切换后中断应报失败'; fi
[ "$(head -n 1 "$install/.restore-progress")" = switching ] || fail '中断前没有记录进度'
retained=$(cat "$VERIFY_IMAGES/retained")
if sh "$install/install.sh" rollback --yes > "$output" 2>&1; then fail '切换已提交时应暂停新回退'; fi
grep -Fq '上次数据库切换中断' "$output" && grep -Fq "$retained" "$output" || fail '没有提示原库名和中断阶段'
grep -F 'docker exec postgres sh -c' "$output" | grep -Fq "sh '$retained' && rm -f -- '$install/.restore-progress'" ||
  fail '继续命令缺少正确的原库名或进度文件路径'
grep -Fxq 'ALTER DATABASE :"live" RENAME TO :"scratch";' "$output" || fail '复原命令没有保留当前库'
grep -Fxq 'ALTER DATABASE :"previous" RENAME TO :"live";' "$output" || fail '复原命令没有把原库换回正式库名'
sed -n '/^  docker stop picus &&$/,/^  rm -f -- /p' "$output" | sh -n || fail '复原命令不能直接交给 sh 执行'
[ "$(cat "$VERIFY_IMAGES/retained")" = "$retained" ] || fail '中断后的重试改动了原库'
! grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '中断后启动了平台'
printf '%s\n' '通过：切换已提交但未记完成时，回退会列出保留的原库和继续指引'

setup_restore restore-start-failed
if VERIFY_FAIL_PLATFORM_START=1 restore_fixture > "$output" 2>&1; then fail '平台启动失败时恢复应报失败'; fi
[ "$(head -n 1 "$install/.restore-progress")" = switched ] || fail '启动失败时应保留已切换的进度'
[ -f "$VERIFY_IMAGES/retained" ] || fail '启动失败时应保留原库'
[ "$(sed -n 's/^  docker exec postgres .* && rm -f -- //p' "$output")" = "'$install/.restore-progress'" ] ||
  fail '启动失败提示应给出独立一行的收尾命令'
printf '%s\n' '通过：恢复后平台启动失败时保留原库，并给出可复制的收尾命令'

# A rollback whose backup holds no Picus database is refused before the platform is stopped.
setup_install rollback-empty "$VERIFY_VERSION"
mkdir "$scenario/backup" "$install/previous"
printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
printf '%s\n' "$old_version" > "$scenario/backup/VERSION"
printf '%s\n' "$scenario/backup" > "$install/previous/BACKUP"
printf '%s\n' "$old_version" > "$install/previous/VERSION"
cp "$install/install.sh" "$install/application.yaml" "$install/.compose.env" "$install/previous/"
printf '%s\n' sha256:installed > "$install/previous/IMAGE_ID"
rollback_check 0
grep -Fq '旧版' "$output" && grep -Fq '保留当前数据卷' "$output" || fail '旧快照未说明完整性和数据卷恢复限制'
if VERIFY_RESTORE_LINEAGE=empty sh "$install/install.sh" rollback --yes > "$output" 2>&1; then
  fail '回退应拒绝空数据库备份'
fi
grep -Fq '备份里没有已初始化的 Picus 数据库' "$output" || fail '回退缺少拒绝说明：空数据库备份'
! grep -Fxq 'stop picus' "$VERIFY_EVENTS" || fail "回退在校验备份之前停了平台：$(cat "$VERIFY_EVENTS")"
[ "$(head -n 1 "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '回退拒绝后安装版本发生变化'
printf '%s\n' '通过：回退拒绝空数据库备份且不停平台'

setup_install rollback-version "$VERIFY_VERSION"
backup_version=0.0.9
mkdir "$scenario/backup" "$install/previous"
printf '%s\n' 'fake db.dump' > "$scenario/backup/db.dump"
printf '%s\n' "$backup_version" > "$scenario/backup/VERSION"
printf '%s\n' "$scenario/backup" > "$install/previous/BACKUP"
printf '%s\n' "$old_version" > "$install/previous/VERSION"
cp "$install/install.sh" "$install/application.yaml" "$install/.compose.env" "$install/previous/"
printf '%s\n' sha256:installed > "$install/previous/IMAGE_ID"
cp -R "$install" "$scenario/before"
rollback_check 1
if sh "$install/install.sh" rollback --yes > "$output" 2>&1; then
  fail '回退应拒绝版本不符的备份'
fi
grep -F "$backup_version" "$output" | grep -Fq "$old_version" || fail '回退拒绝说明未列出备份和目标版本'
assert_unchanged
assert_events ''
printf '%s\n' '通过：回退拒绝版本不符的备份'

VERIFY_VERSION=0.1.0-rc.1
setup_package
setup_install downgrade-to-rc 0.1.0
printf '%s\n' 0.1.0 > "$install/EDGE_VERSION"
cp -R "$install" "$scenario/before"
cp -R "$VERIFY_DATA_ROOT" "$scenario/data-before"
if sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '正式版升级到预发布版应被拒绝'
fi
grep -Fq 'upgrade 不做降级' "$output" || fail '缺少降级拒绝说明'
assert_unchanged
diff -r "$scenario/data-before" "$VERIFY_DATA_ROOT" >&2 || fail '拒绝降级后数据目录发生变化'
[ ! -s "$VERIFY_LOG" ] || fail '拒绝降级前调用了 Docker'
printf '%s\n' '通过：正式版拒绝降级到预发布版'

VERIFY_VERSION=0.1.0
setup_package
setup_install upgrade-from-rc 0.1.0-rc.1
printf '%s\n' 0.1.0-rc.1 > "$install/EDGE_VERSION"
if ! VERIFY_LINEAGE=ok sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; then
  fail '预发布版升级到正式版失败'
fi
assert_events "$upgrade_events"
[ "$(cat "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '安装版本未更新为正式版'
grep -Fq '本包推荐 Edge 0.1.0，Edge 需单独升级' "$output" || fail '缺少 Edge 正式版升级提示'
printf '%s\n' '通过：预发布版升级到正式版'

# A first install with an application.yaml put in place (a new machine taking a backup's, or after a purge)
# has no VERSION: there is nothing installed to compare with, and only empty data is accepted.
setup_placed() {  # setup_placed <scenario name>: only the application.yaml in the install directory
  setup_install "$1" "$VERIFY_VERSION"
  find "$install" -mindepth 1 ! -name application.yaml -exec rm -rf {} +
  rm "$VERIFY_DATA_ROOT/.picus-volume" "$VERIFY_DATA_ROOT/postgres/PG_VERSION" "$VERIFY_DATA_ROOT/postgres/global/pg_control"
  rmdir "$VERIFY_DATA_ROOT/postgres/global"
  rm "$VERIFY_IMAGES/container"
}

setup_placed install-placed
if ! sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '新机器沿用备份里的 application.yaml 安装失败'
fi
[ "$(cat "$install/VERSION")" = "$VERIFY_VERSION" ] || fail '新机器安装后版本不对'
assert_package_record
grep -Fq '沿用已有的' "$output" || fail '新机器安装没有沿用放进来的 application.yaml'
[ "$(grep -c '^load$' "$VERIFY_EVENTS")" = 1 ] || fail "新机器安装重复加载了平台镜像：$(cat "$VERIFY_EVENTS")"
grep -Fq "$VERIFY_PACKAGE_ID" "$output" || fail '新机器安装没有报告所用平台镜像的 ID'
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '新机器安装没有启动平台'
diff -u "$pkg/config/loki.yaml" "$install/config/loki.yaml" || fail '新安装的 Loki 配置应沿用包内默认值'
printf '%s\n' '通过：新机器沿用备份里的 application.yaml 安装，不要求版本记录'

setup_placed install-placed-data
printf '%s\n' 17 > "$VERIFY_DATA_ROOT/postgres/PG_VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '没有版本记录却已有数据库数据时安装应被拒绝'
fi
grep -Fq '没有安装记录（VERSION），项目 picus-upgrade-offline 却已有数据库数据' "$output" || fail '已有数据库数据的拒绝缺少说明'
assert_unchanged
! grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail '拒绝前启动了平台'
printf '%s\n' '通过：没有版本记录、数据目录里已有数据库时安装被拒绝'

setup_placed install-placed-volume
cp -R "$install" "$scenario/before"
if VERIFY_VOLUMES=picus-upgrade-offline_postgres-data sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '没有版本记录却已有数据库卷时安装应被拒绝'
fi
grep -Fq '却已有数据库数据' "$output" || fail '已有数据库卷的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：没有版本记录、已有数据库卷时安装被拒绝'

setup_install install-other-version 0.0.9
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已安装其他版本时 install 应被拒绝'
fi
grep -Fq "里已安装 Picus 0.0.9，与发布包版本 $VERIFY_VERSION 不同" "$output" || fail '版本不同的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：已安装其他版本时 install 仍要求改用 upgrade'

setup_install install-no-version "$VERIFY_VERSION"
rm "$install/VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '有 .compose.env 却没有 VERSION 时 install 应被拒绝'
fi
grep -Fq '却没有 VERSION' "$output" || fail '缺少 VERSION 的拒绝缺少说明'
assert_unchanged
printf '%s\n' '通过：有上次启动的设置却没有 VERSION 时 install 被拒绝'

# install run again over this version: another build is refused before the release files are copied or
# anything starts; the same build goes through as before.
setup_install install-other-build "$VERIFY_VERSION"
cp -R "$install" "$scenario/before"
if sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已装同版本时 install 重跑不同镜像的包应被拒绝'
fi
grep -Fq "同版本 $VERIFY_VERSION 的这次构建（$VERIFY_PACKAGE_ID）与已安装的（sha256:installed）不同" "$output" ||
  fail 'install 重跑不同镜像的拒绝缺少说明'
assert_unchanged
assert_tags "$VERIFY_VERSION" sha256:installed
! grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail 'install 重跑拒绝前启动了平台'
printf '%s\n' '通过：已装同版本时 install 重跑不同镜像的包被拒绝，标签改回已安装的构建'

setup_install install-same-build "$VERIFY_VERSION" "$VERIFY_PACKAGE_ID"
if ! sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
  fail '已装同版本时 install 重跑同一镜像的包失败'
fi
assert_tags "$VERIFY_VERSION" "$VERIFY_PACKAGE_ID"
grep -Fxq 'up -d' "$VERIFY_EVENTS" || fail 'install 重跑同一镜像没有启动平台'
printf '%s\n' '通过：已装同版本时 install 重跑同一镜像的包照常完成'

(
  VERIFY_VERSION=0.1.7
  setup_package
  setup_install legacy-disk 0.1.6
  rm "$install/.picus-data" "$VERIFY_DATA_ROOT/.picus-volume"
  rmdir "$VERIFY_DATA_ROOT/alertmanager-config"
  cp -R "$install" "$scenario/before"
  upgrade_disk() { sh "$pkg/install.sh" upgrade --dir "$install" --yes --wait-timeout 1 > "$output" 2>&1; }
  mv "$VERIFY_DATA_ROOT/postgres" "$scenario/real-pg"
  mkdir "$VERIFY_DATA_ROOT/postgres"
  if upgrade_disk; then fail '旧版空数据目录被接管'; fi
  [ ! -s "$VERIFY_LOG" ] && [ -z "$(ls -A "$VERIFY_DATA_ROOT/postgres")" ] || fail '旧站空目录触发了 Docker 或初始化'
  rmdir "$VERIFY_DATA_ROOT/postgres"
  mv "$scenario/real-pg" "$VERIFY_DATA_ROOT/postgres"
  if VERIFY_VOLUME_DEVICE=/wrong upgrade_disk; then fail '旧站登记了指向别处的数据库卷'; fi
  if VERIFY_WRONG_STATION=1 upgrade_disk; then fail '旧站通过本地免密连接误登记了另一站的数据库'; fi
  if VERIFY_DATABASE_ID=123 upgrade_disk; then fail '旧站登记了与运行中数据库身份不符的磁盘'; fi
  if VERIFY_LINEAGE=empty upgrade_disk; then fail '旧站登记了无 Picus 数据的空库'; fi
  [ ! -e "$VERIFY_DATA_ROOT/.picus-volume" ] && [ ! -e "$VERIFY_DATA_ROOT/alertmanager-config" ] ||
    fail '未确认旧数据库前更改了数据盘'
  assert_unchanged
  upgrade_disk || fail '原 0.1.6 数据盘未能升级'
  [ -s "$install/.picus-data" ] && [ -s "$VERIFY_DATA_ROOT/.picus-volume" ] &&
    [ -d "$VERIFY_DATA_ROOT/alertmanager-config" ] || fail '已验证旧站未登记身份或补齐辅助卷'
  printf '%s\n' '通过：0.1.6 只接管已初始化、卷路径与运行数据库身份相符且有 Picus 谱系的原盘'

  setup_placed disk-retry
  if VERIFY_INCOMPLETE_SET=1 sh "$pkg/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; then
    fail '首次安装在镜像不全时仍继续启动'
  fi
  [ ! -e "$install/VERSION" ] && [ ! -e "$install/.compose.env" ] && [ ! -e "$VERIFY_DATA_ROOT/.picus-volume" ] ||
    fail '镜像预检失败留下了误导重试的安装记录'
  retry_install() { sh "$1/install.sh" install --dir "$install" --skip-checks --wait-timeout 1 > "$output" 2>&1; }
  if VERIFY_FAIL_CREATE=1 retry_install "$pkg"; then fail '未模拟创建容器失败'; fi
  [ -s "$install/.picus-data" ] && [ ! -s "$VERIFY_DATA_ROOT/postgres/PG_VERSION" ] || fail '创建失败未保留待初始化状态'
  if sh "$install/install.sh" start > "$output" 2>&1; then fail 'start 接管了未完成的安装'; fi
  cp "$install/application.yaml" "$scenario/original.yaml"
  printf '\n# changed\n' >> "$install/application.yaml"
  if retry_install "$install"; then fail '改变原配置后仍可续装'; fi
  cp "$scenario/original.yaml" "$install/application.yaml"
  cp "$install/lib/images/verify.sh" "$scenario/verified-helper"
  printf 'echo unsafe > "%s"\n' "$scenario/untrusted" >> "$install/lib/images/verify.sh"
  if retry_install "$install"; then fail '安装目录重装执行了被修改的镜像校验程序'; fi
  [ ! -e "$scenario/untrusted" ] || fail '校验完成前加载了被修改的镜像校验程序'
  cp "$scenario/verified-helper" "$install/lib/images/verify.sh"
  if VERIFY_FAIL_PLATFORM_START=1 retry_install "$install"; then fail '未模拟平台首次启动失败'; fi
  [ -f "$VERIFY_IMAGES/unmigrated" ] || fail '未模拟已有 PostgreSQL、平台尚未迁移的站点'
  retry_install "$install" || fail '同盘同配置缺少首次迁移时不能续装'
  assert_package_record
  [ "$(grep -c '^initdb$' "$VERIFY_EVENTS")" = 1 ] || fail '安装重试重复初始化了数据库'
  if VERIFY_LINEAGE=empty retry_install "$install"; then fail '完成站点被当作待初始化的空库'; fi
  printf '%s\n' '通过：首次安装中断后仅原盘原配置可续装，重装复核本地镜像校验程序，完成后拒绝空库'

  setup_placed disk-first
  rm "$install/application.yaml"
  mv "$VERIFY_DATA_ROOT" "$scenario/unused"
  sh "$pkg/install.sh" install --dir "$install" --data-dir "$VERIFY_DATA_ROOT" --registry "$VERIFY_REGISTRY" --skip-checks --wait-timeout 1 > "$output" 2>&1 ||
    fail '全新独立数据盘安装失败'
  [ "$(grep -c '^initdb$' "$VERIFY_EVENTS")" = 1 ] || fail '首次安装没有恰好初始化一次'
  printf '%s\n' 'site record' > "$VERIFY_DATA_ROOT/postgres/record"
  cp -R "$install" "$scenario/before"
  cp -R "$VERIFY_DATA_ROOT" "$scenario/data-before"
  : > "$VERIFY_LOG"
  # A failure discovered only while removing the lock would leave the operator
  # with an unsuccessful uninstall and an already deleted database.
  printf '\n' >> "$install/lib/images/LOCK"
  project=$(sed -n 's/^COMPOSE_PROJECT_NAME=//p' "$install/.compose.env")
  if sh "$install/install.sh" uninstall --dir "$install" --purge --confirm-purge "$project" > "$output" 2>&1; then
    fail '站点镜像清单损坏仍允许删除数据'
  fi
  grep -q '镜像清单或校验程序已改变' "$output" && [ ! -s "$VERIFY_LOG" ] &&
    diff -r "$scenario/data-before" "$VERIFY_DATA_ROOT" || fail '清理在镜像清单预检前已发生副作用'
  cp "$scenario/before/lib/images/LOCK" "$install/lib/images/LOCK"
  assert_unchanged
  reject_disk() {
    if sh "$@" --dir "$install" > "$output" 2>&1; then fail "数据盘失效后仍执行了 $*"; fi
    grep -Eq '数据盘|独立数据目录|数据库身份' "$output" && [ ! -s "$VERIFY_LOG" ] ||
      fail "数据盘失效后 $* 未在调用 Docker 前明确拒绝"
    assert_unchanged
  }
  mv "$VERIFY_DATA_ROOT" "$scenario/detached"
  mkdir "$VERIFY_DATA_ROOT"
  for action in start restart apply; do reject_disk "$install/install.sh" "$action"; done
  reject_disk "$install/install.sh" start postgres
  reject_disk "$install/install.sh" restart picus
  reject_disk "$pkg/install.sh" upgrade-check
  reject_disk "$pkg/install.sh" upgrade --yes
  reject_disk "$pkg/install.sh" install --skip-checks
  [ -z "$(ls -A "$VERIFY_DATA_ROOT")" ] || fail '卸载后底层空目录被写入'
  mkdir "$VERIFY_DATA_ROOT/picus" "$VERIFY_DATA_ROOT/postgres"
  printf '%s\n' aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa > "$VERIFY_DATA_ROOT/.picus-volume"
  reject_disk "$install/install.sh" start
  mv "$VERIFY_DATA_ROOT" "$scenario/wrong"
  mv "$scenario/detached" "$VERIFY_DATA_ROOT"
  printf QQQQQQQQ > "$VERIFY_DATA_ROOT/postgres/global/pg_control"
  reject_disk "$install/install.sh" restart
  reject_disk "$pkg/install.sh" upgrade --yes
  cp "$scenario/data-before/postgres/global/pg_control" "$VERIFY_DATA_ROOT/postgres/global/pg_control"
  if VERIFY_DATA_KIB=1023 sh "$pkg/install.sh" upgrade-check --dir "$install" --min-free-mib 1 > "$output" 2>&1; then
    fail '升级预检忽略了独立数据盘空间不足'
  fi
  [ ! -s "$VERIFY_LOG" ] || fail '独立数据盘空间预检调用了 Docker'
  sh "$install/install.sh" start --wait-timeout 1 > "$output" 2>&1 || fail '挂回原盘后不能启动'
  diff -r "$scenario/data-before" "$VERIFY_DATA_ROOT" && cmp "$scenario/before/.picus-data" "$install/.picus-data" &&
    [ "$(grep -c '^initdb$' "$VERIFY_EVENTS")" = 1 ] || fail '挂回原数据盘后记录、身份或初始化次数发生变化'
  VERIFY_DATA_KIB=345678 sh "$install/bin/picus" doctor > "$output" 2>&1 || fail '数据盘诊断失败'
  grep -Fxq 'data filesystem: free KiB=345678, used=60%' "$output" &&
    ! grep -Eq 'private-device|private-mount|fake-password' "$output" || fail '诊断容量有误或泄露了挂载信息'
  printf '%s\n' '通过：独立盘首次安装只初始化一次，空挂载点、错盘与错库均在启动前拦截，挂回原盘保留站点和记录'
)
