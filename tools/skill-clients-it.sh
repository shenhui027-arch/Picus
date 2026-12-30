#!/usr/bin/env bash
# Integration tests of the Edge's native skill-tool clients against real servers, two major versions
# of each where the operations differ: Redis 6 and 7 (7 also with TLS), MySQL 5.7 and 8.4 (8.4 with
# its own self-signed certificates), PostgreSQL 13 and 16, Kafka in ZooKeeper mode (Confluent 7.7,
# Kafka 3.7) and in KRaft mode (Kafka 3.9, PLAINTEXT and SASL PLAIN / SCRAM-SHA-256), ZooKeeper 3.9,
# TiDB 7.5 (standalone), PD 7.5, StarRocks 3.3 (all-in-one). Each runs in a throwaway container on a private network; the
# tests skip without the PICUS_IT_* variables this script sets.
# Added images typically need approximately 15–25 GiB unpacked, depending on platform and shared layers.
# Ephemeral containers and their volumes are removed. Images are left for the operator.
# Go runs in a container, as in tools/gate.sh, so the host only needs Docker.
# Usage: tools/skill-clients-it.sh [go test -run pattern]
# Set ONLY=s2a to run the observability, Docker, and Keepalived integration fixtures.
# ONLY=s2b 用 S2B_GROUPS 选择夹具，分组名用逗号分隔。
# S2B_GROUPS 未设置或为空时，默认 clickhouse,nginx,haproxy,es,rabbitmq,nacos。
# 还可选 eureka,ds,router,orchestrator,galera。es 包含 Elasticsearch 和 OpenSearch。
# S2B_EUREKA=1、S2B_DS=1、S2B_ROUTER=1、S2B_ORC=1 分别追加对应分组。
# 示例：ONLY=s2b S2B_GROUPS=nginx,haproxy tools/skill-clients-it.sh
# galera 按顺序运行 MariaDB 10.6、11.4 和 PXC 8.0，PXC 使用 linux/amd64。
# 单独运行：ONLY=s2b S2B_GROUPS=galera tools/skill-clients-it.sh
# ONLY=s3 顺序运行 SQL Server、Oracle、MongoDB、etcd 和 RocketMQ 夹具。
# Set WAIT_SECONDS to change the readiness retry limit (default 300, with a one-second delay).
# Set WITH_TIKV=1 to run the TiDB/PD matrix with one TiKV per version.
# The verification record (one table row per operation, variant and version) is written to
# skill-clients-record.md in the current directory.
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2
RUN=${1:-.}
ONLY=${ONLY:-}
WAIT_SECONDS=${WAIT_SECONDS:-300}
WITH_TIKV=${WITH_TIKV:-0}
NET=${NET_PREFIX:-picus-it}-$$
S3_FIXTURE_PREFIX=it-
S3_SQLSRV_FIXTURE_SECRET="${S3_FIXTURE_PREFIX}SqlSrv_1_$$"
S3_SQLSRV_MONITOR_SECRET="${S3_FIXTURE_PREFIX}SqlRead_1_$$"
S3_ORA_FIXTURE_SECRET="${S3_FIXTURE_PREFIX}Oracle_1_$$"
S3_ORA_MONITOR_SECRET="${S3_FIXTURE_PREFIX}OraRead_1_$$"

if [ "$ONLY" = s3 ]; then
  (
    set -e -o pipefail
    work=$(mktemp -d "${TMPDIR:-/tmp}/picus-s3.XXXXXX")
    work=$(cd "$work" && { pwd -W 2>/dev/null || pwd -P; })
    names=()
    net_ready=0
    cleanup_s3() {
      for name in "${names[@]}"; do docker rm -fv "$name" >/dev/null 2>&1 || true; done
      if [ "$net_ready" = 1 ]; then docker network rm "$NET" >/dev/null 2>&1 || true; fi
      rm -rf "$work"
    }
    trap cleanup_s3 EXIT

    s3_run() {
      local name=$1
      shift
      MSYS_NO_PATHCONV=1 docker run -d --name "$name" --network "$NET" "$@" >/dev/null
      names+=("$name")
    }
    s3_remove() {
      for name in "${names[@]}"; do docker rm -fv "$name" >/dev/null; done
      names=()
    }
    s3_wait() {
      local label=$1 attempt
      shift
      for ((attempt=0; attempt<WAIT_SECONDS; attempt++)); do
        if "$@" >/dev/null 2>&1; then return; fi
        sleep 1
      done
      printf 'skill-clients-it: %s 未就绪\n' "$label" >&2
      return 1
    }
    s3_test() {
      local component=$1 endpoint=$2 series=$3
      shift 3
      MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$work:/it:ro" \
        -e "PICUS_IT_S3_COMPONENT=$component" -e "PICUS_IT_S3_ENDPOINT=$endpoint" -e "PICUS_IT_S3_SERIES=$series" \
        "$@" golang:1.27-alpine /it/s3.test -test.v -test.run "^TestITS3$/${RUN}"
    }
    s3_record() {
      printf '| 组件 | 版本 | 操作 | 变体 | 结果 | 故障复现 |\n|---|---|---|---|---|---|\n'
      local component series variant
      while read -r component series; do
        awk -v component="$component" -v series="$series" '
          /^- id: / { id = $3 }
          /^    - versions: / {
            variant = $0; sub(/^    - versions: "/, "", variant); sub(/"$/, "", variant)
            if (component == "sqlserver" && ((series == "15.0" && variant !~ />=15/) ||
                (series == "16.0" && variant !~ />=16/))) next
            if (component == "rocketmq" && series == "4.9.7" && variant !~ />=4/) next
            gsub(/\|/, "\\\\|", variant)
            printf "| %s | %s | %s | %s | 待容器实测 | 待容器实测 |\n", component, series, id, variant
          }
        ' "$ROOT/server/internal/skillops/ops/$component.yaml"
      done <<'EOF'
sqlserver 15.0
sqlserver 16.0
oracle 21
oracle 23
mongodb 4.4
mongodb 7.0
etcd 3.4
etcd 3.5
rocketmq 4.9.7
rocketmq 5.3.1
EOF
    }

    s3_record > "$ROOT/skill-clients-record.md"
    docker network create "$NET" >/dev/null
    net_ready=1
    cp server/go.mod "$work/s3.mod"
    cp server/go.sum "$work/s3.sum"
    MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo:ro" -v "$work:/it" \
      -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
      -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
      -e CGO_ENABLED=0 golang:1.27-alpine \
      go test -mod=mod -modfile=/it/s3.mod -c -o /it/s3.test ./internal/skillclient/

    for release in 2019 2022; do
      series=15.0
      grant='VIEW SERVER STATE'
      if [ "$release" = 2022 ]; then series=16.0; grant='VIEW SERVER PERFORMANCE STATE'; fi
      name=picus-it-s3-sqlserver
      s3_run "$name" --platform linux/amd64 --memory 2g -e ACCEPT_EULA=Y -e MSSQL_AGENT_ENABLED=true \
        -e "MSSQL_SA_PASSWORD=$S3_SQLSRV_FIXTURE_SECRET" "mcr.microsoft.com/mssql/server:$release-latest"
      s3_sqlcmd() {
        MSYS_NO_PATHCONV=1 docker exec -i -e "SQLCMDPASSWORD=$S3_SQLSRV_FIXTURE_SECRET" "$name" \
          /opt/mssql-tools18/bin/sqlcmd -S localhost -U sa -C -b "$@"
      }
      s3_wait "$name" s3_sqlcmd -Q 'SELECT 1'
      s3_sqlcmd <<EOF
CREATE LOGIN picus_s3 WITH PASSWORD = '$S3_SQLSRV_MONITOR_SECRET';
GRANT $grant TO picus_s3;
GRANT VIEW ANY DEFINITION TO picus_s3;
USE msdb;
CREATE USER picus_s3 FOR LOGIN picus_s3;
GRANT SELECT ON dbo.sysjobs TO picus_s3;
GRANT SELECT ON dbo.sysjobhistory TO picus_s3;
GRANT SELECT ON dbo.backupset TO picus_s3;
GRANT SELECT ON dbo.suspect_pages TO picus_s3;
GO
EOF
      s3_test sqlserver "$name:1433" "$series" -e PICUS_IT_S3_USER=picus_s3 \
        -e "PICUS_IT_S3_SECRET=$S3_SQLSRV_MONITOR_SECRET" -e PICUS_IT_S3_TLS=skip-verify
      s3_remove
    done

    for release in 21 23; do
      service=XEPDB1
      image=gvenzl/oracle-xe:21-slim
      if [ "$release" = 23 ]; then service=FREEPDB1; image=gvenzl/oracle-free:23-slim; fi
      name=picus-it-s3-oracle
      s3_run "$name" --platform linux/amd64 --memory 2g -e "ORACLE_PASSWORD=$S3_ORA_FIXTURE_SECRET" "$image"
      s3_wait "$name" docker exec "$name" healthcheck.sh
      docker exec -i "$name" sqlplus -s / as sysdba <<EOF
WHENEVER SQLERROR EXIT FAILURE
ALTER SESSION SET CONTAINER = $service;
CREATE USER picus_s3 IDENTIFIED BY "$S3_ORA_MONITOR_SECRET";
GRANT CREATE SESSION TO picus_s3;
GRANT SELECT ON SYS.V_\$INSTANCE TO picus_s3;
GRANT SELECT ON SYS.V_\$DATABASE TO picus_s3;
GRANT SELECT ON SYS.V_\$PDBS TO picus_s3;
GRANT SELECT ON SYS.V_\$PARAMETER TO picus_s3;
EXIT
EOF
      s3_test oracle "$name:1521" "$release." -e PICUS_IT_S3_USER=picus_s3 \
        -e "PICUS_IT_S3_SECRET=$S3_ORA_MONITOR_SECRET" -e "PICUS_IT_S3_DATABASE=$service"
      s3_remove
    done

    for release in 4.4 7.0; do
      name=picus-it-s3-mongodb
      mongo_shell=mongosh
      if [ "$release" = 4.4 ]; then mongo_shell=mongo; fi
      s3_run "$name" --memory 768m "mongo:$release" mongod --replSet picus --bind_ip_all --wiredTigerCacheSizeGB 0.25
      s3_wait "$name" docker exec "$name" "$mongo_shell" --quiet --eval 'quit(db.adminCommand({ping:1}).ok === 1 ? 0 : 1)'
      docker exec "$name" "$mongo_shell" --quiet --eval \
        "quit(rs.initiate({_id:'picus',members:[{_id:0,host:'$name:27017'}]}).ok === 1 ? 0 : 1)" >/dev/null
      s3_wait "$name primary" docker exec "$name" "$mongo_shell" --quiet --eval 'quit(db.isMaster().ismaster ? 0 : 1)'
      s3_test mongodb "$name:27017" "$release"
      s3_remove
    done

    for release in v3.4.36 v3.5.21; do
      name=picus-it-s3-etcd
      s3_run "$name" --memory 256m "quay.io/coreos/etcd:$release" /usr/local/bin/etcd \
        --listen-client-urls http://0.0.0.0:2379 --advertise-client-urls "http://$name:2379"
      s3_wait "$name" docker exec "$name" /usr/local/bin/etcdctl endpoint health
      s3_test etcd "$name:2379" "${release:1:3}"
      s3_remove
    done

    for release in 4.9.7 5.3.1; do
      ns=picus-it-s3-namesrv
      broker=picus-it-s3-broker
      image=apache/rocketmq:$release
      s3_run "$ns" --memory 600m -e 'JAVA_OPT_EXT=-Xms256m -Xmx256m -Xmn128m' "$image" sh mqnamesrv
      s3_wait "$ns" docker exec "$ns" sh -c 'grep -q "boot success" "$HOME/logs/rocketmqlogs/namesrv.log"'
      s3_run "$broker" --memory 1200m -e 'JAVA_OPT_EXT=-Xms512m -Xmx512m -Xmn256m' \
        -e "NAMESRV_ADDR=$ns:9876" "$image" sh mqbroker -n "$ns:9876"
      s3_wait "$broker" docker exec "$broker" sh -c 'grep -q "boot success" "$HOME/logs/rocketmqlogs/broker.log"'
      s3_test rocketmq "$ns:9876" "$release" -e PICUS_IT_S3_NODE=namesrv
      s3_test rocketmq "$broker:10911" "$release" -e PICUS_IT_S3_NODE=broker
      s3_remove
    done
    printf 'verification record: %s/skill-clients-record.md\n' "$ROOT"
  )
  exit $?
fi
# Fixture logins for throwaway test containers (DolphinScheduler image default, MySQL Router REST user).
DS_FIXTURE_LOGIN=dolphinscheduler123
ROUTER_FIXTURE_USER=it-mon:it-monpass
NAMES="prometheus2 prometheus3 alertmanager25 alertmanager28 grafana9 grafana11 loki29 loki34 tempo23 tempo27 otel96 otel158 docker20 docker27 keepalived18 keepalived24"
s2b_has_group() { [[ ",$s2b_groups," == *",$1,"* ]]; }
if [ "$ONLY" = s2b ]; then
  s2b_groups=${S2B_GROUPS:-clickhouse,nginx,haproxy,es,rabbitmq,nacos}
  s2b_group_pattern='clickhouse|nginx|haproxy|es|rabbitmq|nacos|eureka|ds|router|orchestrator|galera'
  if ! [[ $s2b_groups =~ ^($s2b_group_pattern)(,($s2b_group_pattern))*$ ]]; then
    printf 'skill-clients-it: invalid S2B_GROUPS: %s\n' "$s2b_groups" >&2
    exit 2
  fi
  [ "${S2B_EUREKA:-0}" != 1 ] || s2b_groups+=,eureka
  [ "${S2B_DS:-0}" != 1 ] || s2b_groups+=,ds
  [ "${S2B_ROUTER:-0}" != 1 ] || s2b_groups+=,router
  [ "${S2B_ORC:-0}" != 1 ] || s2b_groups+=,orchestrator

  s2b_base_names=
  s2b_has_group clickhouse && s2b_base_names+=" clickhouse228 clickhouse258"
  s2b_has_group nginx && s2b_base_names+=" nginx120 nginx128 nginx-hidden"
  s2b_has_group haproxy && s2b_base_names+=" hap-upstream haproxy22 haproxy30 haproxy31"
  [ -z "$s2b_base_names" ] || s2b_base_names+=" ready"
  NAMES=$s2b_base_names
  s2b_has_group es && NAMES+=" es717 es819 os13 os219"
  s2b_has_group rabbitmq && NAMES+=" rabbit38 rabbit312 rabbit41"
  s2b_has_group nacos && NAMES+=" nacos14 nacos24 nacos30"
  s2b_has_group eureka && NAMES+=" eureka110 eureka20"
  s2b_has_group ds && NAMES+=" ds31 ds32 ds33"
  s2b_has_group router && NAMES+=" router router-mysql router-client"
  s2b_has_group orchestrator && NAMES+=" orchestrator s2b-orc-m s2b-orc-r1 s2b-orc-r2"
  s2b_has_group galera && NAMES+=" galera106 galera114 pxc80"
elif [ "$ONLY" != s2a ]; then
  NAMES="redis6 redis redis-tls mysql57 mysql postgres13 postgres zookeeper kafka-zk-zookeeper kafka-zk kafka tidb pd starrocks redis8 redis8-cluster valkey8 valkey9 mysql80 mysql97 mysql267 mysql-gr mariadb114 mariadb-galera pxc proxysql postgres17 postgres18 postgres16-standby postgres16-cascade zookeeper-srvr kafka41 tidb85 pd85 starrocks40 $NAMES"
  WITHOUT_TIKV=1
  if [ "$WITH_TIKV" = 1 ]; then
    WITHOUT_TIKV=0
    NAMES="$NAMES tikv tikv85"
  fi
fi
WORK=$(mktemp -d "${TMPDIR:-/tmp}/picus-it.XXXXXX") || exit 2
# Docker bind mounts below disable MSYS path conversion.
WORK=$(cd "$WORK" && { pwd -W 2>/dev/null || pwd -P; }) || exit 2
RECORD_OUT=${PICUS_IT_REPORT:-$(pwd)/skill-clients-record.md}
cleanup() {
  for n in $NAMES; do docker rm -fv "$NET-$n" >/dev/null 2>&1; done
  if [ "$ONLY" != s2b ]; then
    docker volume rm "$NET-docker20-run" "$NET-docker27-run" >/dev/null 2>&1
  fi
  docker network rm "$NET" >/dev/null 2>&1
  rm -rf "$WORK"
}
trap cleanup EXIT
fail() { echo "skill-clients-it: $*" >&2; exit 1; }
wait_for() {  # wait_for <what> <command...>
  local what=$1; shift
  for _ in $(seq 1 "$WAIT_SECONDS"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  fail "$what did not become ready"
}
run() {  # run <name> <docker run arguments...>: the container answers to <name> on the network
  local name=$1; shift
  MSYS_NO_PATHCONV=1 docker run -d --name "$NET-$name" --network "$NET" --network-alias "$name" "$@" >/dev/null || fail "cannot start $name"
}

start_it_galera() {
  local name=$1 version=$2
  run "$name" -e MARIADB_ROOT_PASSWORD=it-root-pass -e MARIADB_ROOT_HOST=% "mariadb:$version" \
    --wsrep-on=ON --wsrep-provider=/usr/lib/galera/libgalera_smm.so \
    --wsrep-cluster-name=picus-it --wsrep-cluster-address=gcomm:// --wsrep-new-cluster \
    --binlog-format=ROW --innodb-autoinc-lock-mode=2 --wsrep-sst-method=rsync --innodb-buffer-pool-size=64M
}

# 旧矩阵的 PXC 初始化及证书配置。
start_it_pxc() {
  local name=$1
  docker pull --platform linux/amd64 percona/percona-xtradb-cluster:8.0 >/dev/null || return 1
  mkdir -p "$WORK/pxc/cert" "$WORK/pxc/config"
  chmod 777 "$WORK/pxc/cert"
  MSYS_NO_PATHCONV=1 docker run --rm --platform linux/amd64 -v "$WORK/pxc/cert:/cert" \
    percona/percona-xtradb-cluster:8.0 mysql_ssl_rsa_setup -d /cert || fail "PXC certificates"
  cat > "$WORK/pxc/config/custom.cnf" <<'EOF'
[mysqld]
ssl-ca=/cert/ca.pem
ssl-cert=/cert/server-cert.pem
ssl-key=/cert/server-key.pem
[sst]
encrypt=4
ssl-ca=/cert/ca.pem
ssl-cert=/cert/server-cert.pem
ssl-key=/cert/server-key.pem
EOF
  run "$name" --platform linux/amd64 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% -e CLUSTER_NAME=picus-it \
    -v "$WORK/pxc/cert:/cert" -v "$WORK/pxc/config:/etc/percona-xtradb-cluster.conf.d" \
    percona/percona-xtradb-cluster:8.0
}

docker network create "$NET" >/dev/null || fail "cannot create the network"

# Legacy fixtures, including their certificates and readiness checks.
if [ "$ONLY" != s2a ] && [ "$ONLY" != s2b ]; then
# A CA and a server certificate for the Redis TLS port. The certificate names the container, but the
# tests also cover a check of the chain alone (tls: verify with ca_file).
MSYS_NO_PATHCONV=1 docker run --rm -v "$WORK:/c" alpine:3.20 sh -c '
  apk add --no-cache openssl >/dev/null && cd /c &&
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=picus-it-ca" -keyout ca.key -out ca.pem 2>/dev/null &&
  openssl req -newkey rsa:2048 -nodes -subj "/CN=redis-tls" -keyout redis.key -out redis.csr 2>/dev/null &&
  printf "subjectAltName=DNS:redis-tls\n" > san.ext &&
  openssl x509 -req -in redis.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -extfile san.ext -out redis.pem 2>/dev/null &&
  chmod 644 *' || fail "cannot make certificates"

run redis6 redis:6.2 redis-server --requirepass it-redis-pass --latency-monitor-threshold 1
run redis redis:7 redis-server --requirepass it-redis-pass --latency-monitor-threshold 1 --enable-debug-command yes
run redis-tls -v "$WORK:/tls:ro" redis:7 redis-server --port 0 --tls-port 6380 \
  --tls-cert-file /tls/redis.pem --tls-key-file /tls/redis.key --tls-ca-cert-file /tls/ca.pem --tls-auth-clients no \
  --requirepass it-redis-pass
run mysql57 --platform linux/amd64 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:5.7
run mysql -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:8.4
run postgres13 -e POSTGRES_PASSWORD=it-root-pass postgres:13 -c shared_preload_libraries=pg_stat_statements
run postgres -e POSTGRES_PASSWORD=it-root-pass postgres:16 -c shared_preload_libraries=pg_stat_statements
run zookeeper -e ZOO_4LW_COMMANDS_WHITELIST='*' zookeeper:3.9

# Kafka in ZooKeeper mode: Confluent Platform 7.7 (Apache Kafka 3.7) with its own ZooKeeper.
run kafka-zk-zookeeper -e ZOOKEEPER_CLIENT_PORT=2181 confluentinc/cp-zookeeper:7.7.1
run kafka-zk -e KAFKA_BROKER_ID=1 -e KAFKA_ZOOKEEPER_CONNECT=kafka-zk-zookeeper:2181 \
  -e KAFKA_LISTENERS=PLAINTEXT://:9092 -e KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://kafka-zk:9092 \
  -e KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1 -e KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS=0 confluentinc/cp-kafka:7.7.1

# Kafka in KRaft mode with a PLAINTEXT listener and a SASL_PLAINTEXT one taking PLAIN and SCRAM-SHA-256.
mkdir -p "$WORK/kafka"
cat > "$WORK/kafka/server.properties" <<'EOF'
process.roles=broker,controller
node.id=1
controller.quorum.voters=1@localhost:9093
listeners=PLAINTEXT://:9092,SASL://:9094,CONTROLLER://:9093
advertised.listeners=PLAINTEXT://kafka:9092,SASL://kafka:9094
listener.security.protocol.map=PLAINTEXT:PLAINTEXT,SASL:SASL_PLAINTEXT,CONTROLLER:PLAINTEXT
controller.listener.names=CONTROLLER
inter.broker.listener.name=PLAINTEXT
sasl.enabled.mechanisms=PLAIN,SCRAM-SHA-256
listener.name.sasl.plain.sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required user_picus="it-kafka-pass";
listener.name.sasl.scram-sha-256.sasl.jaas.config=org.apache.kafka.common.security.scram.ScramLoginModule required;
offsets.topic.replication.factor=1
transaction.state.log.replication.factor=1
transaction.state.log.min.isr=1
group.initial.rebalance.delay.ms=0
log.dirs=/tmp/kraft-combined-logs
EOF
run kafka -v "$WORK/kafka:/mnt/shared/config:ro" apache/kafka:3.9.1

# The default uses embedded TiDB storage and standalone PD. With TiKV, bootstrap before starting TiDB.
# https://github.com/pingcap/tidb-docker-compose/blob/master/docker-compose.yml
run_tidb_pair() {
  local tidb=$1 pd=$2 tikv=$3 version=$4
  run "$pd" "pingcap/pd:$version" --name="$pd" --data-dir=/data \
    --client-urls=http://0.0.0.0:2379 --advertise-client-urls="http://$pd:2379" \
    --peer-urls=http://0.0.0.0:2380 --advertise-peer-urls="http://$pd:2380" --initial-cluster="$pd=http://$pd:2380"
  if [ "$WITH_TIKV" = 1 ]; then
    wait_for "$pd" docker exec "$NET-$pd" sh -c 'wget -qO- http://127.0.0.1:2379/pd/api/v1/version'
    run "$tikv" "pingcap/tikv:$version" --addr=0.0.0.0:20160 --advertise-addr="$tikv:20160" --data-dir=/data --pd="$pd:2379"
    wait_for "$tikv bootstrap" docker exec "$NET-$pd" sh -c \
      'wget -qO- http://127.0.0.1:2379/pd/api/v1/stores | grep -Eq "\"count\"[[:space:]]*:[[:space:]]*[1-9]"'
    run "$tidb" "pingcap/tidb:$version" --store=tikv --path="$pd:2379" --advertise-address="$tidb"
  else
    run "$tidb" "pingcap/tidb:$version"
  fi
}
run_tidb_pair tidb pd tikv v7.5.1

# StarRocks all-in-one (FE and BE in one container).
run starrocks starrocks/allin1-ubuntu:3.3.9


# Added matrix. Fixture credentials are local to the disposable Docker network.
run redis8 redis:8.0 redis-server --requirepass it-redis-pass --enable-debug-command yes --latency-monitor-threshold 1 --io-threads 2
run redis8-cluster redis:8.0 redis-server --requirepass it-redis-pass --cluster-enabled yes --latency-monitor-threshold 1
wait_for redis8-cluster docker exec "$NET-redis8-cluster" redis-cli -a it-redis-pass --no-auth-warning ping
docker exec "$NET-redis8-cluster" redis-cli -a it-redis-pass --no-auth-warning CLUSTER ADDSLOTSRANGE 0 16383 | grep -qx OK || fail "Redis cluster slots"
run valkey8 valkey/valkey:8.1 valkey-server --requirepass it-redis-pass --enable-debug-command yes --latency-monitor-threshold 1
run valkey9 valkey/valkey:9.0 valkey-server --requirepass it-redis-pass --enable-debug-command yes --latency-monitor-threshold 1

# https://hub.docker.com/_/mysql and the MySQL 8.4 Group Replication bootstrap guide.
run mysql80 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:8.0.44
run mysql97 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:9.7
run mysql267 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:26.7
run mysql-gr -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% mysql:8.4 \
  --server-id=23 --gtid-mode=ON --enforce-gtid-consistency=ON --log-bin=mysql-bin \
  --plugin-load-add=group_replication.so \
  --loose-group-replication-group-name=9bf09239-e975-4bff-a325-70cf7ebad44a \
  --loose-group-replication-start-on-boot=OFF \
  --loose-group-replication-communication-stack=XCOM \
  --loose-group-replication-local-address=mysql-gr:33061 \
  --loose-group-replication-group-seeds=mysql-gr:33061

run mariadb114 -e MARIADB_ROOT_PASSWORD=it-root-pass -e MARIADB_ROOT_HOST=% mariadb:11.4
start_it_galera mariadb-galera 11.4
PXC_ADDRESS=
if start_it_pxc pxc; then
  PXC_ADDRESS=pxc:3306
else
  echo "skill-clients-it: PXC 8.0 image unavailable, its test will skip" >&2
fi

run postgres17 -e POSTGRES_PASSWORD=it-root-pass postgres:17 -c shared_preload_libraries=pg_stat_statements
run postgres18 -e POSTGRES_PASSWORD=it-root-pass postgres:18 -c shared_preload_libraries=pg_stat_statements
run zookeeper-srvr -e ZOO_4LW_COMMANDS_WHITELIST=srvr -e ZOO_ADMINSERVER_ENABLED=true -e ZOO_ADMINSERVER_PORT=8080 zookeeper:3.9

# Apache Kafka's official image, combined broker/controller with KRaft.
mkdir -p "$WORK/kafka41"
cat > "$WORK/kafka41/server.properties" <<'EOF'
process.roles=broker,controller
node.id=1
controller.quorum.voters=1@localhost:9093
listeners=PLAINTEXT://:9092,CONTROLLER://:9093
advertised.listeners=PLAINTEXT://kafka41:9092
listener.security.protocol.map=PLAINTEXT:PLAINTEXT,CONTROLLER:PLAINTEXT
inter.broker.listener.name=PLAINTEXT
controller.listener.names=CONTROLLER
offsets.topic.replication.factor=1
transaction.state.log.replication.factor=1
transaction.state.log.min.isr=1
group.initial.rebalance.delay.ms=0
log.dirs=/tmp/kraft-combined-logs
EOF
run kafka41 -v "$WORK/kafka41:/mnt/shared/config:ro" apache/kafka:4.1.1

run_tidb_pair tidb85 pd85 tikv85 v8.5.7
run starrocks40 starrocks/allin1-ubuntu:4.0.8

wait_for redis8 docker exec "$NET-redis8" redis-cli -a it-redis-pass --no-auth-warning ping
wait_for valkey8 docker exec "$NET-valkey8" valkey-cli -a it-redis-pass --no-auth-warning ping
wait_for valkey9 docker exec "$NET-valkey9" valkey-cli -a it-redis-pass --no-auth-warning ping
wait_for kafka41 docker exec "$NET-kafka41" /opt/kafka/bin/kafka-broker-api-versions.sh --bootstrap-server localhost:9092
docker exec "$NET-kafka41" /opt/kafka/bin/kafka-topics.sh --bootstrap-server localhost:9092 \
  --create --if-not-exists --topic picus-it-consumer --partitions 1 --replication-factor 1 >/dev/null || fail "Kafka 4.1 consumer topic"
docker exec -d "$NET-kafka41" /opt/kafka/bin/kafka-console-consumer.sh --bootstrap-server localhost:9092 \
  --topic picus-it-consumer --group picus-it-consumer --consumer-property group.protocol=consumer || fail "Kafka consumer protocol fixture"
wait_for pd85 docker exec "$NET-pd85" sh -c 'wget -qO- http://127.0.0.1:2379/pd/api/v1/version'
wait_for starrocks40 docker exec "$NET-starrocks40" sh -c 'mysql -h127.0.0.1 -P9030 -uroot -e "SHOW BACKENDS" | grep -q true'

wait_for redis6 docker exec "$NET-redis6" redis-cli -a it-redis-pass --no-auth-warning ping
wait_for redis docker exec "$NET-redis" redis-cli -a it-redis-pass --no-auth-warning ping
wait_for mysql57 docker exec "$NET-mysql57" mysql -uroot -pit-root-pass -e "SELECT 1"
wait_for mysql docker exec "$NET-mysql" mysql -uroot -pit-root-pass -e "SELECT 1"
wait_for postgres13 docker exec "$NET-postgres13" pg_isready -U postgres
wait_for postgres docker exec "$NET-postgres" pg_isready -U postgres
wait_for zookeeper docker exec "$NET-zookeeper" sh -c 'echo ruok | nc -w 2 localhost 2181 | grep -q imok'
wait_for kafka-zk docker exec "$NET-kafka-zk" kafka-broker-api-versions --bootstrap-server localhost:9092
wait_for kafka docker exec "$NET-kafka" /opt/kafka/bin/kafka-broker-api-versions.sh --bootstrap-server localhost:9092
wait_for pd docker exec "$NET-pd" sh -c 'wget -qO- http://127.0.0.1:2379/pd/api/v1/version'
wait_for starrocks docker exec "$NET-starrocks" sh -c 'mysql -h127.0.0.1 -P9030 -uroot -e "SHOW BACKENDS" | grep -q true'
# TiDB's images lack a SQL client, so probe them from the MySQL container.
for m in tidb tidb85; do
  wait_for "$m" docker exec "$NET-mysql" mysql --protocol=TCP -h"$m" -P4000 -uroot -e 'SELECT 1'
done

# Read-only accounts, as the deployment guide recommends.

for m in mysql80 mysql97 mysql267 mysql-gr; do
  wait_for "$m" docker exec "$NET-$m" mysql -uroot -pit-root-pass -e 'SELECT 1'
done
if [ -n "$PXC_ADDRESS" ]; then
  wait_for pxc docker exec "$NET-pxc" mysql -uroot -pit-root-pass -e 'SELECT 1'
fi
for m in mariadb114 mariadb-galera; do
  wait_for "$m" docker exec "$NET-$m" mariadb -uroot -pit-root-pass -e 'SELECT 1'
  docker exec "$NET-$m" mariadb -uroot -pit-root-pass -e "CREATE USER 'picus_ro'@'%' IDENTIFIED BY 'it-mysql-pass';
    GRANT PROCESS, REPLICATION CLIENT, REPLICA MONITOR ON *.* TO 'picus_ro'@'%';
    GRANT SELECT ON performance_schema.* TO 'picus_ro'@'%';" || fail "$m user"
done
docker exec "$NET-mysql-gr" mysql -uroot -pit-root-pass -e "CREATE USER 'picus_recovery'@'%' IDENTIFIED BY 'it-recovery-pass';
  GRANT REPLICATION SLAVE, CONNECTION_ADMIN ON *.* TO 'picus_recovery'@'%';
  SET GLOBAL group_replication_bootstrap_group=ON;
  START GROUP_REPLICATION USER='picus_recovery', PASSWORD='it-recovery-pass';
  SET GLOBAL group_replication_bootstrap_group=OFF;" || fail "Group Replication bootstrap"
wait_for mysql-gr docker exec "$NET-mysql-gr" sh -c \
  'mysql -uroot -pit-root-pass -N -e "SELECT MEMBER_STATE FROM performance_schema.replication_group_members" | grep -qx ONLINE'

# https://proxysql.com/documentation/getting-started/ — 6032 for the stats account.
cat > "$WORK/proxysql.cnf" <<'EOF'
datadir="/var/lib/proxysql"
admin_variables=
{
    admin_credentials="admin:admin"
    stats_credentials="picus_stats:it-proxy-pass"
    mysql_ifaces="0.0.0.0:6032"
}
mysql_variables=
{
    interfaces="0.0.0.0:6033"
    monitor_username="picus_ro"
    monitor_password="it-mysql-pass"
    commands_stats=true
    query_digests=true
}
mysql_servers=
(
    { address="mysql", port=3306, hostgroup=10 }
)
EOF
chmod 644 "$WORK/proxysql.cnf"
run proxysql -v "$WORK/proxysql.cnf:/etc/proxysql.cnf:ro" proxysql/proxysql:2.7.3
wait_for proxysql docker exec "$NET-mysql" mysql --protocol=TCP -hproxysql -P6032 -upicus_stats -pit-proxy-pass -e 'SELECT 1'

for m in mysql57 mysql mysql80 mysql97 mysql267 mysql-gr ${PXC_ADDRESS:+pxc}; do
  docker exec "$NET-$m" mysql -uroot -pit-root-pass -e "CREATE USER 'picus_ro'@'%' IDENTIFIED BY 'it-mysql-pass';
    GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'picus_ro'@'%'; GRANT SELECT ON sys.* TO 'picus_ro'@'%';
    GRANT SELECT ON performance_schema.* TO 'picus_ro'@'%';" || fail "$m user"
done
docker cp "$NET-mysql:/var/lib/mysql/ca.pem" "$WORK/mysql-ca.pem" >/dev/null || fail "mysql ca"
for p in postgres13 postgres postgres17 postgres18; do
  wait_for "$p" docker exec "$NET-$p" pg_isready -U postgres
  docker exec "$NET-$p" psql -U postgres -v ON_ERROR_STOP=1 -c "CREATE ROLE picus_ro LOGIN PASSWORD 'it-pg-pass'; GRANT pg_monitor TO picus_ro; CREATE EXTENSION pg_stat_statements WITH SCHEMA public;" >/dev/null || fail "$p user"
done

# PostgreSQL 16 primary -> standby -> cascade. The second receiver forces a row in the
# standby's pg_stat_replication, so a primary-only WAL function would actually be evaluated.
docker exec "$NET-postgres" psql -U postgres -v ON_ERROR_STOP=1 -c \
  "CREATE ROLE picus_repl REPLICATION LOGIN PASSWORD 'it-repl-pass'" >/dev/null || fail "PostgreSQL replication role"
docker exec "$NET-postgres" sh -c 'printf "\nhost replication picus_repl 0.0.0.0/0 scram-sha-256\n" >> "$PGDATA/pg_hba.conf"' || fail "replication HBA"
docker exec "$NET-postgres" psql -U postgres -c 'SELECT pg_reload_conf()' >/dev/null || fail "reload replication HBA"
for replica in postgres16-standby postgres16-cascade; do
  upstream=postgres
  application=picus-standby
  if [ "$replica" = postgres16-cascade ]; then
    upstream=postgres16-standby
    application=picus-cascade
  fi
  run "$replica" -e UPSTREAM="$upstream" -e REPL_APPLICATION="$application" postgres:16 bash -ec '
    install -d -m 700 -o postgres -g postgres "$PGDATA"
 \
    gosu postgres pg_basebackup -d "host=$UPSTREAM user=picus_repl password=it-repl-pass application_name=$REPL_APPLICATION" \
    -D "$PGDATA" -R -X stream --checkpoint=fast
    exec gosu postgres postgres -c shared_preload_libraries=pg_stat_statements -c hot_standby=on'
  wait_for "$replica" docker exec "$NET-$replica" sh -c 'psql -U postgres -Atc "SELECT pg_is_in_recovery()" | grep -qx t'
done
wait_for cascading-sender docker exec "$NET-postgres16-standby" sh -c \
  "psql -U postgres -Atc \"SELECT state FROM pg_stat_replication WHERE application_name='picus-cascade'\" | grep -qx streaming"

docker exec "$NET-kafka" /opt/kafka/bin/kafka-configs.sh --bootstrap-server localhost:9092 --alter \
  --add-config 'SCRAM-SHA-256=[iterations=4096,password=it-kafka-pass]' --entity-type users --entity-name picus >/dev/null || fail "kafka scram user"
chmod 644 "$WORK"/*.pem 2>/dev/null
fi

mkdir -p "$WORK/record" && : > "$WORK/record/record.md"
# s2b 夹具。每个组件在同一块内维护容器、就绪检查和测试环境变量。
if [ "$ONLY" = s2b ]; then
  s2b_env=()
  it_s2b_http() {
    MSYS_NO_PATHCONV=1 docker run --rm --name "$NET-ready" --network "$NET" alpine:3.20 \
      wget -q -T 3 -O - "$1"
  }

  if s2b_has_group clickhouse; then
    mkdir -p "$WORK/s2b/clickhouse"
    # ClickHouse：两版各有内嵌 Keeper、复制表、分发队列和失败日志。
    cat > "$WORK/s2b/clickhouse/users.xml" <<'EOF'
<clickhouse>
  <profiles>
    <it_ro_profile><readonly>1</readonly></it_ro_profile>
    <it_ro2_profile><readonly>2</readonly></it_ro2_profile>
  </profiles>
  <users>
    <it_admin>
      <password>it-admin-pass</password>
      <networks><ip>::/0</ip></networks>
      <profile>default</profile>
      <quota>default</quota>
    </it_admin>
    <it_ro>
      <password>it-ro-pass</password>
      <networks><ip>::/0</ip></networks>
      <profile>it_ro_profile</profile>
      <quota>default</quota>
    </it_ro>
    <it_ro2>
      <password>it-ro2-pass</password>
      <networks><ip>::/0</ip></networks>
      <profile>it_ro2_profile</profile>
      <quota>default</quota>
    </it_ro2>
  </users>
</clickhouse>
EOF
    cat > "$WORK/s2b/clickhouse/cluster.xml" <<'EOF'
<clickhouse>
  <listen_host>0.0.0.0</listen_host>
  <macros><shard>01</shard><replica>r1</replica></macros>
  <keeper_server>
    <tcp_port>9181</tcp_port><server_id>1</server_id>
    <log_storage_path>/var/lib/clickhouse/coordination/log</log_storage_path>
    <snapshot_storage_path>/var/lib/clickhouse/coordination/snapshots</snapshot_storage_path>
    <coordination_settings><operation_timeout_ms>10000</operation_timeout_ms><session_timeout_ms>30000</session_timeout_ms></coordination_settings>
    <raft_configuration><server><id>1</id><hostname>localhost</hostname><port>9234</port></server></raft_configuration>
  </keeper_server>
  <zookeeper><node><host>localhost</host><port>9181</port></node></zookeeper>
  <remote_servers>
    <it_cluster><shard><replica><host>localhost</host><port>9000</port></replica></shard></it_cluster>
    <it_bad><shard><replica><host>127.0.0.1</host><port>2</port></replica></shard></it_bad>
  </remote_servers>
  <query_log><ttl>event_date + INTERVAL 1 DAY</ttl></query_log>
</clickhouse>
EOF
    it_clickhouse_sql() {
      docker exec "$NET-$1" clickhouse-client --user it_admin --password it-admin-pass --query "$2"
    }
    for version in 22.8 25.8; do
      name=clickhouse${version/.}
      run "$name" --memory 1g --ulimit nofile=262144:262144 \
        -v "$WORK/s2b/clickhouse/users.xml:/etc/clickhouse-server/users.d/users-it.xml:ro" \
        -v "$WORK/s2b/clickhouse/cluster.xml:/etc/clickhouse-server/config.d/cluster-it.xml:ro" \
        "clickhouse/clickhouse-server:$version"
      wait_for "$name HTTP" it_s2b_http "http://$name:8123/ping"
      wait_for "$name native" it_clickhouse_sql "$name" 'SELECT 1'
      it_clickhouse_sql "$name" "CREATE DATABASE IF NOT EXISTS it_db" || fail "$name database fixture"
      wait_for "$name Keeper" it_clickhouse_sql "$name" \
        "CREATE TABLE IF NOT EXISTS it_db.r1 (id UInt64) ENGINE=ReplicatedMergeTree('/clickhouse/tables/{shard}/it_db/r1','{replica}') ORDER BY id"
      for sql in \
        'INSERT INTO it_db.r1 VALUES (1),(2),(3)' \
        'CREATE TABLE it_db.m1 (a UInt64, b String) ENGINE=MergeTree ORDER BY a' \
        "INSERT INTO it_db.m1 VALUES (1,'it-business-data'),(3,'it-business-data')" \
        "ALTER TABLE it_db.m1 UPDATE b = toString(throwIf(a=3, 'it-mutation-boom')) WHERE 1" \
        'CREATE TABLE it_db.dbad (id UInt64) ENGINE=Distributed(it_bad,it_db,r1,rand())' \
        'INSERT INTO it_db.dbad SETTINGS prefer_localhost_replica=0 VALUES (1),(2),(3)' \
        'CREATE TABLE it_db.dt (a UInt64) ENGINE=MergeTree ORDER BY a' \
        'INSERT INTO it_db.dt VALUES (1)' \
        'ALTER TABLE it_db.dt DETACH PARTITION tuple()' \
        "CREATE DICTIONARY it_db.dic (id UInt64) PRIMARY KEY id SOURCE(CLICKHOUSE(HOST '127.0.0.1' PORT 2 USER 'it_dictuser' PASSWORD 'it-dict-secret' DB 'it_db' TABLE 'r1')) LIFETIME(300) LAYOUT(HASHED())"; do
        it_clickhouse_sql "$name" "$sql" || fail "$name data fixture"
      done
      it_clickhouse_sql "$name" 'SELECT id FROM it_db.not_exist' >/dev/null 2>&1 || true
      it_clickhouse_sql "$name" 'SYSTEM FLUSH LOGS' || fail "$name query log fixture"
    done
    s2b_env+=(
      -e PICUS_IT_CLICKHOUSE228_ADDR=clickhouse228:8123 -e PICUS_IT_CLICKHOUSE258_ADDR=clickhouse258:8123
      -e PICUS_IT_CLICKHOUSE_USER=it_admin -e PICUS_IT_CLICKHOUSE_PASSWORD=it-admin-pass
      -e PICUS_IT_CLICKHOUSE_RO_USER=it_ro -e PICUS_IT_CLICKHOUSE_RO_PASSWORD=it-ro-pass
    )
  fi

  if s2b_has_group nginx; then
    mkdir -p "$WORK/s2b/nginx"
    # nginx：新旧两线和 server_tokens off，后者使用另外登记的状态路径。
    cat > "$WORK/s2b/nginx/default.conf" <<'EOF'
server {
    listen 80;
    location = /nginx_status { stub_status; }
    location = /fixture_status { stub_status; }
}
EOF
    printf 'server_tokens off;\n' > "$WORK/s2b/nginx/tokens-off.conf"
    for version in 1.20 1.28; do
      name=nginx${version/.}
      run "$name" --memory 128m \
        -v "$WORK/s2b/nginx/default.conf:/etc/nginx/conf.d/default.conf:ro" "nginx:$version"
      wait_for "$name" it_s2b_http "http://$name/nginx_status"
    done
    run nginx-hidden --memory 128m \
      -v "$WORK/s2b/nginx/default.conf:/etc/nginx/conf.d/default.conf:ro" \
      -v "$WORK/s2b/nginx/tokens-off.conf:/etc/nginx/conf.d/00-tokens.conf:ro" nginx:1.28
    wait_for nginx-hidden it_s2b_http 'http://nginx-hidden/fixture_status'
    s2b_env+=(
      -e PICUS_IT_NGINX120_ADDR=nginx120:80 -e PICUS_IT_NGINX128_ADDR=nginx128:80
      -e PICUS_IT_NGINX_HIDDEN_ADDR=nginx-hidden:80
    )
  fi

  if s2b_has_group haproxy; then
    mkdir -p "$WORK/s2b/haproxy"
    # HAProxy：两代 CSV、带认证/隐藏版本的监听器和带 ?stats 的 URI。
    cat > "$WORK/s2b/haproxy/haproxy.cfg" <<'EOF'
global
    log stdout format raw local0
    maxconn 200
    stats timeout 30s
defaults
    mode http
    log global
    timeout connect 2s
    timeout client 10s
    timeout server 10s
    option httplog
frontend web
    bind :8080
    default_backend app
    # 触发 5xx / 4xx 计数
    acl is_fail path_beg /fail
    use_backend failing if is_fail
backend app
    balance roundrobin
    option httpchk GET /
    server up1 hap-upstream:80 check inter 2s
    server dead1 127.0.0.1:2 check inter 2s fall 2 rise 2
    server maint1 hap-upstream:80 check inter 2s disabled
backend failing
    server bad1 127.0.0.1:1
# 开启 admin 的 stats 页面，用来核实 GET 是否有副作用
listen stats_admin
    bind :8404
    stats enable
    stats uri /stats
    stats admin if TRUE
# 带认证、只读的 stats 页面
listen stats_ro
    bind :8405
    stats enable
    stats uri /stats
    stats auth it-stats:it-pass
# 隐藏版本号的 stats 页面，评估 HTML 页脚探测在 hide-version 下的表现
listen stats_hidever
    bind :8406
    stats enable
    stats uri /stats
    stats hide-version
listen stats_alt
    bind :8407
    stats enable
    stats uri /haproxy?stats
EOF
    it_haproxy_ready() {
      local csv
      csv=$(it_s2b_http "http://$1:8404/stats;csv;scope=app") || return 1
      grep -q '^app,up1,.*,UP,' <<< "$csv" && grep -q '^app,dead1,.*,DOWN,' <<< "$csv"
    }
    run hap-upstream --memory 64m nginx:1.28
    wait_for hap-upstream it_s2b_http 'http://hap-upstream/'
    for version in 2.2 3.0 3.1; do
      name=haproxy${version/.}
      run "$name" --memory 128m \
        -v "$WORK/s2b/haproxy/haproxy.cfg:/usr/local/etc/haproxy/haproxy.cfg:ro" "haproxy:$version"
      wait_for "$name health checks" it_haproxy_ready "$name"
      it_s2b_http "http://$name:8080/fail" >/dev/null 2>&1 || true
    done
    s2b_env+=(
      -e PICUS_IT_HAPROXY22_ADDR=haproxy22:8404 -e PICUS_IT_HAPROXY30_ADDR=haproxy30:8404 -e PICUS_IT_HAPROXY31_ADDR=haproxy31:8404
      -e PICUS_IT_HAPROXY_RO_ADDR=haproxy31:8405 -e PICUS_IT_HAPROXY_HIDDEN_ADDR=haproxy31:8406
      -e PICUS_IT_HAPROXY_ALT_ADDR=haproxy31:8407
      -e PICUS_IT_HAPROXY_USER=it-stats -e PICUS_IT_HAPROXY_PASSWORD=it-pass
    )
  fi

  it_s2b_curl() {
    MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" curlimages/curl:8.12.1 \
      -fsS --connect-timeout 3 --max-time 60 -H 'Content-Type: application/json' "$@"
  }


  # 带表单的写请求仅用于这些临时夹具的初始化。
  it_s2b_form() {
    MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" curlimages/curl:8.12.1 \
      -fsS --connect-timeout 3 --max-time 60 "$@"
  }

  start_s2b_nacos() {
    local name=$1 version=$2 base="http://$1:8848/nacos" console="http://$1:8080"
    local pass=it-nacos-pass jwt reply path service=inventory
    local auth=() header=()
    s2b_nacos_token=
    if [ "$version" != 1.4.7 ]; then
      jwt=$(printf 'it-nacos-jwt-secret-0123456789abcdef0123456789' | base64 | tr -d '\r\n')
      # 新镜像启用认证时需要服务端 identity 设置。夹具与客户端请求均不发送该头。
      auth=(-e NACOS_AUTH_ENABLE=true -e "NACOS_AUTH_TOKEN=$jwt" -e NACOS_AUTH_IDENTITY_KEY=it-key -e NACOS_AUTH_IDENTITY_VALUE=it-val)
    fi
    run "$name" -m 1000m -e MODE=standalone -e JVM_XMS=256m -e JVM_XMX=512m \
      -e JVM_XMN=128m "${auth[@]}" "nacos/nacos-server:v$version"
    if [ "$version" = 3.0.3 ]; then
      wait_for "$name console" it_s2b_curl "$console/v3/console/health/readiness"
      it_s2b_form "$console/v3/auth/user/admin" -d "password=$pass" >/dev/null 2>&1 || true
      path="$console/v3/auth/user/login"
    else
      wait_for "$name readiness" it_s2b_curl "$base/v1/console/health/readiness"
      if [ "$version" = 2.4.3 ]; then
        it_s2b_form "$base/v1/auth/users/admin" -d "password=$pass" >/dev/null 2>&1 || true
      fi
      path="$base/v1/auth/login"
    fi
    if [ "$version" != 1.4.7 ]; then
      reply=$(it_s2b_form "$path" -d "username=nacos&password=$pass") || fail "$name login fixture"
      s2b_nacos_token=$(printf '%s' "$reply" | sed -n 's/.*"accessToken"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
      [ -n "$s2b_nacos_token" ] || fail "$name token fixture"
      header=(-H "accessToken: $s2b_nacos_token")
    fi
    if [ "$version" = 3.0.3 ]; then
      wait_for "$name admin" it_s2b_curl "${header[@]}" "$base/v3/admin/core/state"
      it_s2b_form "${header[@]}" "$base/v3/admin/ns/service" -d "serviceName=$service&ephemeral=false" >/dev/null || fail "$name service fixture"
      it_s2b_form "${header[@]}" "$base/v3/admin/ns/instance" \
        -d "serviceName=$service&ip=10.0.2.1&port=7070&ephemeral=false" >/dev/null || fail "$name instance fixture"
    else
      it_s2b_form -X POST "${header[@]}" \
        "$base/v1/ns/instance?serviceName=$service&ip=10.0.2.1&port=7070&ephemeral=false" >/dev/null || fail "$name instance fixture"
    fi
  }

  start_s2b_eureka() {
    local name=$1 boot=$2 cloud=$3 image=maven:3.9-eclipse-temurin-17
    local project="$WORK/s2b/$1" dependency= base="http://$1:8761"
    local auth=() security=()
    mkdir -p "$project/src/main/java/it" "$project/src/main/resources" "$WORK/s2b/m2"
    if [ "$boot" = 3.3.5 ]; then
      dependency='<dependency><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-security</artifactId></dependency>'
      auth=(-u it-eureka:it-eureka-pass)
      security=(-e SPRING_SECURITY_USER_NAME=it-eureka -e SPRING_SECURITY_USER_PASSWORD=it-eureka-pass)
      cat > "$project/src/main/java/it/Security.java" <<'EOF'
package it;

import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.security.config.Customizer;
import org.springframework.security.config.annotation.web.builders.HttpSecurity;
import org.springframework.security.web.SecurityFilterChain;

@Configuration
class Security {
    @Bean
    SecurityFilterChain chain(HttpSecurity http) throws Exception {
        return http.csrf(c -> c.ignoringRequestMatchers("/eureka/**"))
                .authorizeHttpRequests(a -> a.anyRequest().authenticated())
                .httpBasic(Customizer.withDefaults()).build();
    }
}
EOF
    fi
    cat > "$project/pom.xml" <<EOF
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-parent</artifactId><version>$boot</version></parent>
  <groupId>it</groupId><artifactId>eureka-fixture</artifactId><version>1</version>
  <properties><java.version>17</java.version></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.springframework.cloud</groupId><artifactId>spring-cloud-dependencies</artifactId><version>$cloud</version><type>pom</type><scope>import</scope></dependency>
  </dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.springframework.cloud</groupId><artifactId>spring-cloud-starter-netflix-eureka-server</artifactId></dependency>
    <dependency><groupId>org.springframework.boot</groupId><artifactId>spring-boot-starter-actuator</artifactId></dependency>
    $dependency
  </dependencies>
  <build><plugins><plugin><groupId>org.springframework.boot</groupId><artifactId>spring-boot-maven-plugin</artifactId></plugin></plugins></build>
</project>
EOF
    cat > "$project/src/main/java/it/App.java" <<'EOF'
package it;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.cloud.netflix.eureka.server.EnableEurekaServer;

@SpringBootApplication
@EnableEurekaServer
public class App {
    public static void main(String[] args) {
        SpringApplication.run(App.class, args);
    }
}
EOF
    cat > "$project/src/main/resources/application.yml" <<'EOF'
server: {port: 8761}
spring: {application: {name: it-eureka}}
eureka:
  client: {register-with-eureka: false, fetch-registry: false}
  server: {enable-self-preservation: true, renewal-percent-threshold: 0.85, eviction-interval-timer-in-ms: 5000}
  instance: {hostname: localhost}
management:
  endpoints: {web: {exposure: {include: "health,metrics"}}}
  endpoint: {health: {show-details: always}}
EOF
    MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$project:/w" -v "$WORK/s2b/m2:/root/.m2" \
      -w /w "$image" mvn -q -B -DskipTests package || fail "$name Maven fixture"
    run "$name" -m 600m -v "$project/target:/app:ro" "${security[@]}" "$image" \
      java -Xms128m -Xmx320m -jar /app/eureka-fixture-1.jar
    wait_for "$name HTTP" it_s2b_curl "${auth[@]}" "$base/actuator/health"
    local row app id ip status registration
    for row in 'ORDERS orders-1 10.0.0.1 UP' 'ORDERS orders-2 10.0.0.2 DOWN' \
      'PAYMENTS pay-1 10.0.1.1 UP' 'INVENTORY inv-1 10.0.2.1 OUT_OF_SERVICE'; do
      read -r app id ip status <<< "$row"
      registration=$(cat <<EOF
{"instance":{"instanceId":"$id","hostName":"$id","app":"$app","ipAddr":"$ip","vipAddress":"${app,,}","secureVipAddress":"${app,,}","status":"$status","port":{"\$":8080,"@enabled":"true"},"securePort":{"\$":443,"@enabled":"false"},"dataCenterInfo":{"@class":"com.netflix.appinfo.InstanceInfo\$DefaultDataCenterInfo","name":"MyOwn"},"metadata":{"zone":"a","password":"it-meta-secret"},"leaseInfo":{"renewalIntervalInSecs":30,"durationInSecs":90}}}
EOF
)
      it_s2b_curl "${auth[@]}" "$base/eureka/apps/$app" --data-binary "$registration" >/dev/null || fail "$name Eureka registration fixture"
    done
  }

  start_s2b_ds() {
    local name=$1 version=$2 base="http://$1:12345/dolphinscheduler"
    local reply admin viewer tenant user
    s2b_ds_token="it-ds-viewer-0123456789abcdef0123456789"
    run "$name" -m 2500m "apache/dolphinscheduler-standalone-server:$version"
    wait_for "$name HTTP" it_s2b_curl "$base/actuator/health"
    reply=$(it_s2b_form "$base/login" -d 'userName=admin&userPassword='"$DS_FIXTURE_LOGIN") || fail "$name login fixture"
    admin=$(printf '%s' "$reply" | sed -n 's/.*"sessionId"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    [ -n "$admin" ] || fail "$name admin session fixture"
    reply=$(it_s2b_form "$base/tenants" -H "sessionId: $admin" \
      -d 'tenantCode=ittenant&queueId=1&description=t') || fail "$name tenant fixture"
    printf '%s' "$reply" | grep -Eq '"code"[[:space:]]*:[[:space:]]*0[,}]' || fail "$name tenant creation"
    reply=$(it_s2b_curl -H "sessionId: $admin" "$base/tenants/list") || fail "$name tenant list fixture"
    tenant=$(printf '%s' "$reply" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\),[[:space:]]*"tenantCode"[[:space:]]*:[[:space:]]*"ittenant".*/\1/p')
    [ -n "$tenant" ] || fail "$name tenant id fixture"
    reply=$(it_s2b_form "$base/users/create" -H "sessionId: $admin" \
      -d "userName=it-viewer&userPassword=it-Viewer123&tenantId=$tenant&email=a@b.cc&phone=&queue=&state=1") || fail "$name user fixture"
    printf '%s' "$reply" | grep -Eq '"code"[[:space:]]*:[[:space:]]*0[,}]' || fail "$name user creation"
    reply=$(it_s2b_form "$base/login" -d 'userName=it-viewer&userPassword=it-Viewer123') || fail "$name viewer login"
    viewer=$(printf '%s' "$reply" | sed -n 's/.*"sessionId"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    [ -n "$viewer" ] || fail "$name viewer session fixture"
    # 干净的 standalone 库里 admin 是 1，首个普通用户是 2。
    user=2
    reply=$(it_s2b_form "$base/access-tokens" -H "sessionId: $viewer" \
      -d "userId=$user&expireTime=2099-01-01 00:00:00&token=$s2b_ds_token") || fail "$name token fixture"
    printf '%s' "$reply" | grep -Eq '"code"[[:space:]]*:[[:space:]]*0[,}]' || fail "$name token creation"
  }

  start_s2b_search() {
    local name=$1 image=$2 flavor=$3 auth=() security=()
    if [ "$flavor" = elasticsearch ]; then
      security=(-e xpack.security.enabled=false)
      if [ "$name" = es819 ]; then
        security=(-e xpack.security.enabled=true -e xpack.security.http.ssl.enabled=false
          -e xpack.security.transport.ssl.enabled=false -e ELASTIC_PASSWORD=it-es-bootstrap)
        auth=(-u elastic:it-es-bootstrap)
      fi
      run "$name" --memory 1300m -e discovery.type=single-node \
        -e 'ES_JAVA_OPTS=-Xms512m -Xmx512m' -e node.store.allow_mmap=false \
        -e path.repo=/tmp/it-snaps -e xpack.ml.enabled=false "${security[@]}" "$image"
    else
      run "$name" --memory 1300m -e discovery.type=single-node \
        -e 'OPENSEARCH_JAVA_OPTS=-Xms512m -Xmx512m' -e node.store.allow_mmap=false \
        -e path.repo=/tmp/it-snaps -e DISABLE_SECURITY_PLUGIN=true -e DISABLE_INSTALL_DEMO_CONFIG=true "$image"
    fi
    local url="http://$name:9200"
    wait_for "$name HTTP" it_s2b_curl "${auth[@]}" "$url/_cluster/health"
    docker exec -u 0 "$NET-$name" sh -ec 'mkdir -p /tmp/it-snaps && chown 1000:0 /tmp/it-snaps' || fail "$name snapshot path"
    it_s2b_curl "${auth[@]}" -X PUT "$url/it-orders" \
      -d '{"settings":{"number_of_shards":1,"number_of_replicas":1}}' >/dev/null || fail "$name orders"
    it_s2b_curl "${auth[@]}" -X PUT "$url/it-orders/_doc/1?refresh=true" \
      -d '{"customer":"it-business-name-1","card":"it-card-0000-1"}' >/dev/null || fail "$name business fixture"
    it_s2b_curl "${auth[@]}" -X PUT "$url/it-logs-000001" \
      -d '{"settings":{"number_of_shards":1,"number_of_replicas":0},"aliases":{"it-log-write":{"is_write_index":true}}}' >/dev/null || fail "$name logs index"
    it_s2b_curl "${auth[@]}" -X PUT "$url/it-logs-000001/_doc/1?refresh=true" \
      -d '{"msg":"it-log-line-1"}' >/dev/null || fail "$name logs fixture"
    it_s2b_curl "${auth[@]}" -X PUT "$url/_template/it-legacy" \
      -d '{"index_patterns":["it-legacy-*"],"settings":{"number_of_shards":1}}' >/dev/null || fail "$name template"
    it_s2b_curl "${auth[@]}" -X PUT "$url/_cluster/settings" \
      -d '{"persistent":{"cluster.routing.allocation.disk.watermark.low":"90%"}}' >/dev/null || fail "$name watermark"
    it_s2b_curl "${auth[@]}" -X PUT "$url/_snapshot/it-repo" \
      -d '{"type":"fs","settings":{"location":"/tmp/it-snaps/repo1"}}' >/dev/null || fail "$name snapshot repository"
    it_s2b_curl "${auth[@]}" -X PUT "$url/_snapshot/it-repo/it-snap-1?wait_for_completion=true" \
      -d '{"indices":"it-logs-000001","include_global_state":false}' | grep -q '"state":"SUCCESS"' || fail "$name snapshot"
    if [ "$flavor" = elasticsearch ]; then
      it_s2b_curl "${auth[@]}" -X PUT "$url/_ilm/policy/it-policy" \
        -d '{"policy":{"phases":{"hot":{"actions":{"rollover":{"max_age":"30d"}}}}}}' >/dev/null || fail "$name ILM policy"
      it_s2b_curl "${auth[@]}" -X PUT "$url/it-ilm-000001" \
        -d '{"settings":{"index.lifecycle.name":"it-policy","index.lifecycle.rollover_alias":"it-ilm","number_of_replicas":0},"aliases":{"it-ilm":{"is_write_index":true}}}' >/dev/null || fail "$name ILM index"
    else
      it_s2b_curl -X PUT "$url/_plugins/_ism/policies/it-policy" \
        -d '{"policy":{"description":"it","default_state":"hot","states":[{"name":"hot","actions":[],"transitions":[]}]}}' >/dev/null || fail "$name ISM policy"
    fi
    if [ "$name" = es819 ]; then
      it_s2b_curl "${auth[@]}" -X PUT "$url/_security/role/it_monitor_role" \
        -d '{"cluster":["monitor","read_ilm","read_slm","monitor_snapshot"],"indices":[{"names":["*"],"privileges":["monitor","view_index_metadata"]}]}' >/dev/null || fail "$name monitor role"
      it_s2b_curl "${auth[@]}" -X PUT "$url/_security/user/it_monitor" \
        -d '{"password":"it-monitor-pass","roles":["it_monitor_role"]}' >/dev/null || fail "$name monitor account"
    fi
  }

  it_s2b_rabbit_api() {
    local name=$1 method=$2 path=$3
    shift 3
    it_s2b_curl -u it-admin:it-rabbit-admin -X "$method" "http://$name:15672/api/$path" "$@"
  }

  start_s2b_rabbit() {
    local name=$1 version=$2 queue vhost
    run "$name" --hostname "$name" --memory 768m -e RABBITMQ_DEFAULT_USER=it-admin \
      -e RABBITMQ_DEFAULT_PASS=it-rabbit-admin "rabbitmq:$version-management"
    wait_for "$name HTTP" it_s2b_rabbit_api "$name" GET overview
    docker exec -u rabbitmq "$NET-$name" rabbitmq-plugins enable \
      rabbitmq_shovel rabbitmq_shovel_management rabbitmq_federation rabbitmq_federation_management >/dev/null || fail "$name plugins"
    it_s2b_rabbit_api "$name" PUT vhosts/it-vhost -d '{}' || fail "$name virtual host"
    it_s2b_rabbit_api "$name" PUT users/it-mon -d '{"password":"it-rabbit-monitor","tags":"monitoring"}' || fail "$name monitor account"
    it_s2b_rabbit_api "$name" PUT permissions/it-vhost/it-admin \
      -d '{"configure":".*","write":".*","read":".*"}' || fail "$name fixture permissions"
    for vhost in '%2F' it-vhost; do
      it_s2b_rabbit_api "$name" PUT "permissions/$vhost/it-mon" \
        -d '{"configure":"^$","write":"^$","read":".*"}' || fail "$name monitor permissions"
    done
    for queue in q.backlog q.consumed q.shovel-src; do
      it_s2b_rabbit_api "$name" PUT "queues/%2F/$queue" -d '{"durable":true,"arguments":{}}' || fail "$name $queue"
    done
    it_s2b_rabbit_api "$name" PUT queues/%2F/q.quorum \
      -d '{"durable":true,"arguments":{"x-queue-type":"quorum"}}' || fail "$name quorum queue"
    it_s2b_rabbit_api "$name" PUT queues/it-vhost/q.other -d '{"durable":true,"arguments":{}}' || fail "$name second-vhost queue"
    it_s2b_rabbit_api "$name" PUT exchanges/%2F/ex.it -d '{"type":"topic","durable":true}' || fail "$name exchange"
    it_s2b_rabbit_api "$name" POST bindings/%2F/e/ex.it/q/q.consumed \
      -d '{"routing_key":"it.#","arguments":{}}' || fail "$name queue binding"
    for _ in 1 2 3; do
      it_s2b_rabbit_api "$name" POST exchanges/%2F/amq.default/publish \
        -d '{"routing_key":"q.backlog","properties":{},"payload":"it-secret-payload","payload_encoding":"string"}' |
        grep -q '"routed":true' || fail "$name queue backlog"
    done
    it_s2b_rabbit_api "$name" PUT policies/%2F/it-limit \
      -d '{"pattern":"^q[.]backlog$","definition":{"max-length":100},"priority":1,"apply-to":"queues"}' || fail "$name queue policy"
    it_s2b_rabbit_api "$name" PUT parameters/shovel/%2F/it-shovel \
      -d '{"value":{"src-uri":"amqp://it-admin:it-rabbit-admin@127.0.0.1:5672/%2F","src-queue":"q.shovel-src","dest-uri":"amqp://it-admin:it-rabbit-admin@127.0.0.1:5672/it-vhost","dest-queue":"q.other"}}' || fail "$name shovel"
    if [ "$version" = 4.1 ]; then
      it_s2b_rabbit_api "$name" PUT exchanges/it-vhost/ex.it -d '{"type":"topic","durable":true}' || fail "$name upstream exchange"
      it_s2b_rabbit_api "$name" PUT parameters/federation-upstream/%2F/it-up \
        -d '{"value":{"uri":"amqp://it-admin:it-rabbit-admin@127.0.0.1:5672/it-vhost"}}' || fail "$name federation upstream"
      it_s2b_rabbit_api "$name" PUT policies/%2F/it-federation \
        -d '{"pattern":"^ex[.]it$","definition":{"federation-upstream":"it-up"},"apply-to":"exchanges"}' || fail "$name federation policy"
    fi
    wait_for "$name monitoring HTTP" it_s2b_curl -u it-mon:it-rabbit-monitor "http://$name:15672/api/overview"
    wait_for "$name queue stats" s2b_rabbit_backlog "$name"
  }

  s2b_rabbit_backlog() {
    it_s2b_rabbit_api "$1" GET 'queues/%2F/q.backlog' | grep -Eq '"messages_ready"[[:space:]]*:[[:space:]]*3([,}])'
  }
  start_s2b_router_backend() {
    run router-mysql --memory 700m -e MYSQL_ROOT_PASSWORD=it-root -e MYSQL_ROOT_HOST=% mysql:8.0 \
      --server-id=80 --report-host=router-mysql --gtid-mode=ON --enforce-gtid-consistency=ON \
      --log-bin --binlog-checksum=NONE --innodb-buffer-pool-size=128M
    wait_for router-mysql docker exec "$NET-router-mysql" mysql -h127.0.0.1 -uroot -pit-root -e 'SELECT 1'
    docker exec "$NET-router-mysql" mysql -uroot -pit-root -e "CREATE USER 'app'@'%' IDENTIFIED BY 'it-app';" ||
      fail "Router SQL account"
    MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" --entrypoint mysqlsh mysql/mysql-operator:latest \
      --uri root:it-root@router-mysql --js -e \
      "dba.configureInstance('root:it-root@router-mysql',{clusterAdmin:'cadm',clusterAdminPassword:'it-cadm',interactive:false,restart:false}); dba.createCluster('itc80',{interactive:false})" ||
      fail "Router backend cluster"
  }

  router_health_matches() {
    local reply
    reply=$(MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" curlimages/curl:8.12.1 \
      -sS --max-time 5 -w '\n%{http_code}' -u "$ROUTER_FIXTURE_USER" \
      http://router:8080/api/20190715/routes/bootstrap_rw/health) || return 1
    grep -Eq "\"isAlive\"[[:space:]]*:[[:space:]]*$1" <<< "$reply" && grep -qx "$2" <<< "$reply"
  }

  start_s2b_router() {
    local image=$1
    run router --user root --memory 256m --entrypoint sh "$image" -ec '
D=/tmp/picus-router
mysqlrouter --bootstrap cadm:it-cadm@router-mysql:3306 --directory "$D" --user=mysqlrouter --force --conf-use-gr-notifications
awk "/^\\[http_server\\]/{exit} {print}" "$D/mysqlrouter.conf" > "$D/fixture.conf"
printf "it-monpass\nit-monpass\n" | mysqlrouter_passwd set "$D/rest.pwd" it-mon
cat >> "$D/fixture.conf" <<CONF
[routing:it_static]
bind_address=0.0.0.0
bind_port=7001
destinations=router-mysql:3306,127.0.0.1:1
routing_strategy=first-available
protocol=classic
max_connect_errors=3

[http_server]
bind_address=0.0.0.0
port=8080
ssl=0

[http_auth_realm:it_realm]
backend=it_file
method=basic
name=it_realm

[http_auth_backend:it_file]
backend=file
filename=$D/rest.pwd

[rest_api]

[rest_router]
require_realm=it_realm

[rest_routing]
require_realm=it_realm

[rest_metadata_cache]
require_realm=it_realm

[rest_connection_pool]
require_realm=it_realm
CONF
chown -R mysqlrouter "$D"
exec mysqlrouter -c "$D/fixture.conf"'
    wait_for "Router route health" router_health_matches true 200
    run router-client --entrypoint bash mysql:8.0 -ec '
mysql -hrouter -P6446 -uapp -pit-app -e "SELECT SLEEP(900)" &
for _ in 1 2 3 4; do
  (exec 3<>/dev/tcp/router/7001; printf "garbage\n" >&3; sleep 1) || true
done
wait'
    wait_for "Router active connections" router_has_connections
    wait_for "Router blocked hosts" router_has_blocked_hosts
  }

  router_has_connections() {
    it_s2b_curl -u "$ROUTER_FIXTURE_USER" http://router:8080/api/20190715/routes/bootstrap_rw/connections |
      grep -q '"bytesFromServer"'
  }

  router_has_blocked_hosts() {
    it_s2b_curl -u "$ROUTER_FIXTURE_USER" http://router:8080/api/20190715/routes/it_static/blockedHosts |
      grep -Eq '"items"[[:space:]]*:[[:space:]]*\[[[:space:]]*"'
  }

  start_s2b_orchestrator_mysql() {
    local name id=10
    for name in s2b-orc-m s2b-orc-r1 s2b-orc-r2; do
      id=$((id+1))
      run "$name" --memory 450m -e MYSQL_ROOT_PASSWORD=it-root mysql:8.0 \
        --server-id="$id" --report-host="$name" --gtid-mode=ON --enforce-gtid-consistency=ON --log-bin \
        --log-replica-updates=ON --innodb-buffer-pool-size=64M --default-authentication-plugin=mysql_native_password
      wait_for "$name SQL" docker exec "$NET-$name" mysql -h127.0.0.1 -uroot -pit-root -e 'SELECT 1'
      docker exec "$NET-$name" mysql -uroot -pit-root -e "
        SET sql_log_bin=0;
        CREATE USER 'orc_client'@'%' IDENTIFIED BY 'it-orcpass';
        GRANT SUPER, PROCESS, REPLICATION SLAVE, REPLICATION CLIENT, RELOAD ON *.* TO 'orc_client'@'%';
        GRANT SELECT ON mysql.slave_master_info TO 'orc_client'@'%';
        GRANT SELECT ON meta.* TO 'orc_client'@'%';" || fail "$name topology account"
    done
    docker exec "$NET-s2b-orc-m" mysql -uroot -pit-root -e "
      CREATE USER 'it-repl'@'%' IDENTIFIED BY 'it-replpass';
      GRANT REPLICATION SLAVE ON *.* TO 'it-repl'@'%';
      CREATE DATABASE shop;
      CREATE TABLE shop.t(id INT PRIMARY KEY);
      INSERT INTO shop.t VALUES (1);" || fail "Orchestrator source data"
    for name in s2b-orc-r1 s2b-orc-r2; do
      docker exec "$NET-$name" mysql -uroot -pit-root -e "
        CHANGE REPLICATION SOURCE TO SOURCE_HOST='s2b-orc-m', SOURCE_USER='it-repl',
          SOURCE_PASSWORD='it-replpass', SOURCE_AUTO_POSITION=1, GET_SOURCE_PUBLIC_KEY=1;
        START REPLICA;
        SET GLOBAL super_read_only=1;" || fail "$name replication setup"
    done
  }

  start_s2b_orchestrator() {
    local image=$1
    cat > "$WORK/s2b/orchestrator.json" <<'JSON'
{
  "ListenAddress": ":3000",
  "MySQLTopologyUser": "orc_client", "MySQLTopologyPassword": "it-orcpass",
  "BackendDB": "sqlite", "SQLite3DataFile": "/tmp/orc.sqlite3",
  "MySQLConnectTimeoutSeconds": 2, "DefaultInstancePort": 3306,
  "DiscoverByShowSlaveHosts": true, "InstancePollSeconds": 3,
  "HostnameResolveMethod": "none", "MySQLHostnameResolveMethod": "@@report_host",
  "ReasonableReplicationLagSeconds": 5,
  "RecoverMasterClusterFilters": ["*"], "RecoverIntermediateMasterClusterFilters": ["*"],
  "AuthenticationMethod": "multi", "HTTPAuthUser": "it-power", "HTTPAuthPassword": "it-power-pw",
  "RaftEnabled": true, "RaftBind": "orchestrator", "DefaultRaftPort": 10008,
  "RaftDataDir": "/tmp/raft", "RaftNodes": ["orchestrator"]
}
JSON
    run orchestrator --hostname orchestrator --memory 128m \
      -v "$WORK/s2b/orchestrator.json:/etc/orchestrator.conf.json:ro" \
      --entrypoint sh "$image" -ec '
        mkdir -p /tmp/raft
        exec /usr/local/orchestrator/orchestrator -config /etc/orchestrator.conf.json http'
    wait_for "Orchestrator leader" it_s2b_curl -u readonly:it-readonly http://orchestrator:3000/api/leader-check
    # 发现操作只用于临时夹具的初始化。查询用例只使用 readonly 账号。
    it_s2b_curl -u it-power:it-power-pw http://orchestrator:3000/api/discover/s2b-orc-m/3306 >/dev/null ||
      fail "Orchestrator topology discovery"
    wait_for "Orchestrator three discovered instances" orchestrator_has_topology
  }

  orchestrator_has_topology() {
    it_s2b_curl -u readonly:it-readonly http://orchestrator:3000/api/clusters-info |
      grep -Eq '"CountInstances"[[:space:]]*:[[:space:]]*3'
  }

  start_s2b_galera() {
    local name=$1 version=$2 cli=mariadb
    if [ "$name" = pxc80 ]; then
      start_it_pxc "$name" || fail "PXC 8.0 image unavailable"
      cli=mysql
    else
      start_it_galera "$name" "$version"
    fi
    wait_for "$name wsrep_ready" docker exec "$NET-$name" sh -c '
      "$1" -h127.0.0.1 -uroot -pit-root-pass -NBe "$2" |
        grep -Eiq "^wsrep_ready[[:space:]]+ON$"' sh "$cli" "SHOW GLOBAL STATUS LIKE 'wsrep_ready'"
    if [ "$cli" = mariadb ]; then
      # 放入已知的 SST 测试值，便于检查目录输出确实不含凭据。
      docker exec "$NET-$name" "$cli" -uroot -pit-root-pass -e \
        "SET GLOBAL wsrep_sst_auth='it-sst-user:it-galera-sst-pass';" || fail "$name SST fixture"
    fi
    docker exec "$NET-$name" "$cli" -uroot -pit-root-pass -e \
      "CREATE USER 'picus_ro'@'%' IDENTIFIED BY 'it-mysql-pass';
       GRANT PROCESS ON *.* TO 'picus_ro'@'%';
       GRANT SELECT ON performance_schema.* TO 'picus_ro'@'%';" || fail "$name read-only account"
  }
fi

if [ "$ONLY" != s2b ]; then
mkdir -p "$WORK/observability/grafana" "$WORK/observability/loki/rules/fake"
cat > "$WORK/observability/grafana/prometheus.yaml" <<'EOF'
apiVersion: 1
datasources:
  - name: Picus Prometheus
    uid: picus-prometheus
    type: prometheus
    access: proxy
    url: http://prometheus3:9090
    isDefault: true
EOF
cat > "$WORK/observability/loki/rules/fake/rules.yaml" <<'EOF'
groups:
  - name: picus-fixture
    rules:
      - record: picus_fixture:log_entries:rate5m
        expr: sum(rate({job="picus"}[5m]))
EOF
cat > "$WORK/observability/loki29.yml" <<'EOF'
auth_enabled: false
server:
  http_listen_port: 3100
common:
  path_prefix: /tmp/loki
  storage:
    filesystem:
      chunks_directory: /tmp/loki/chunks
      rules_directory: /tmp/loki/rules
  replication_factor: 1
  ring:
    kvstore:
      store: inmemory
schema_config:
  configs:
    - from: '2020-10-24'
      store: tsdb
      object_store: filesystem
      schema: v13
      index:
        prefix: index_
        period: 24h
ruler:
  enable_api: true
  rule_path: /tmp/loki/ruler-tmp
  storage:
    type: local
    local:
      directory: /it-rules
EOF
cp "$WORK/observability/loki29.yml" "$WORK/observability/loki34.yml"
printf '\nlimits_config:\n  volume_enabled: true\n' >> "$WORK/observability/loki34.yml"
cat > "$WORK/observability/tempo.yml" <<'EOF'
server:
  http_listen_port: 3200
distributor:
  receivers:
    otlp:
      protocols:
        grpc:
          endpoint: 0.0.0.0:4317
storage:
  trace:
    backend: local
    wal:
      path: /tmp/tempo/wal
    local:
      path: /tmp/tempo/blocks
EOF
cat > "$WORK/observability/otel-base.yml" <<'EOF'
receivers:
  otlp:
    protocols:
      http:
        endpoint: 0.0.0.0:4318
exporters:
  debug: {}
extensions:
  health_check:
    endpoint: 0.0.0.0:13133
  zpages:
    endpoint: 0.0.0.0:55679
service:
  extensions: [health_check, zpages]
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [debug]
EOF
cp "$WORK/observability/otel-base.yml" "$WORK/observability/otel96.yml"
printf '  telemetry:\n    metrics:\n      address: 0.0.0.0:8888\n' >> "$WORK/observability/otel96.yml"
cp "$WORK/observability/otel-base.yml" "$WORK/observability/otel158.yml"
cat >> "$WORK/observability/otel158.yml" <<'EOF'
  telemetry:
    metrics:
      readers:
        - pull:
            exporter:
              prometheus:
                host: 0.0.0.0
                port: 8888
EOF

run prometheus2 prom/prometheus:v2.45.0
run prometheus3 prom/prometheus:v3.5.0
run alertmanager25 prom/alertmanager:v0.25.0
run alertmanager28 prom/alertmanager:v0.28.0
run grafana9 -e GF_SECURITY_ADMIN_PASSWORD=picus-it-grafana -v "$WORK/observability/grafana:/etc/grafana/provisioning/datasources:ro" grafana/grafana-oss:9.5.21
run grafana11 -e GF_SECURITY_ADMIN_PASSWORD=picus-it-grafana -v "$WORK/observability/grafana:/etc/grafana/provisioning/datasources:ro" grafana/grafana-oss:11.0.0
run loki29 -v "$WORK/observability/loki29.yml:/etc/loki/picus.yaml:ro" \
  -v "$WORK/observability/loki/rules:/it-rules:ro" grafana/loki:2.9.10 -config.file=/etc/loki/picus.yaml
run loki34 -v "$WORK/observability/loki34.yml:/etc/loki/picus.yaml:ro" \
  -v "$WORK/observability/loki/rules:/it-rules:ro" grafana/loki:3.4.2 -config.file=/etc/loki/picus.yaml
run tempo23 -v "$WORK/observability/tempo.yml:/etc/tempo/picus.yaml:ro" grafana/tempo:2.3.1 -config.file=/etc/tempo/picus.yaml
run tempo27 -v "$WORK/observability/tempo.yml:/etc/tempo/picus.yaml:ro" grafana/tempo:2.7.1 -config.file=/etc/tempo/picus.yaml
run otel96 -v "$WORK/observability/otel96.yml:/etc/picus-otel.yaml:ro" otel/opentelemetry-collector-contrib:0.96.0 --config=/etc/picus-otel.yaml
run otel158 -v "$WORK/observability/otel158.yml:/etc/picus-otel.yaml:ro" otel/opentelemetry-collector-contrib:0.158.0 --config=/etc/picus-otel.yaml
run docker20 --privileged -e DOCKER_TLS_CERTDIR= -v "$NET-docker20-run:/var/run" docker:20.10-dind dockerd --host=unix:///var/run/docker.sock
run docker27 --privileged -e DOCKER_TLS_CERTDIR= -v "$NET-docker27-run:/var/run" docker:27-dind dockerd --host=unix:///var/run/docker.sock

for suffix in 18 24; do
  cat > "$WORK/observability/keepalived$suffix.conf" <<EOF
vrrp_instance PICUS_TEST {
  state MASTER
  interface eth0
  virtual_router_id $suffix
  priority 150
  advert_int 1
  authentication {
    auth_type PASS
    auth_pass ItSecret
  }
  virtual_ipaddress {
    192.0.2.$suffix/32 dev eth0 label eth0:picus
  }
}
EOF
  run "keepalived$suffix" --cap-add NET_ADMIN -e DEBIAN_FRONTEND=noninteractive \
    -v "$WORK/observability/keepalived$suffix.conf:/fixture.conf:ro" \
    -v "$WORK/record:/it-record" "ubuntu:$suffix.04" \
    sh -ec 'apt-get update && apt-get install -y --no-install-recommends keepalived &&
      install -m 0600 /fixture.conf /etc/keepalived/picus.conf &&
      exec keepalived -n -l -f /etc/keepalived/picus.conf >/var/log/keepalived.log 2>&1'
done

it_http_ready() { MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" alpine:3.20 wget -q -T 3 -O /dev/null "$1"; }
for endpoint in \
  prometheus2:9090/-/ready prometheus3:9090/-/ready alertmanager25:9093/-/ready alertmanager28:9093/-/ready \
  grafana9:3000/api/health grafana11:3000/api/health loki29:3100/ready loki34:3100/ready \
  tempo23:3200/ready tempo27:3200/ready otel96:13133/ otel158:13133/; do
  wait_for "$endpoint" it_http_ready "http://$endpoint"
done
for name in docker20 docker27; do
  wait_for "$name" docker exec "$NET-$name" docker info
  docker exec "$NET-$name" docker run -d --name picus-flap --restart always alpine:3.20 \
    sh -c 'echo restarting; sleep 11; exit 1' >/dev/null || fail "$name restart fixture"
  docker exec "$NET-$name" docker run -d --name picus-secret -e PICUS_FIXTURE_SECRET=picus-it-env-secret alpine:3.20 \
    sh -c 'echo token=picus-it-log-secret; exec sleep 3600' >/dev/null || fail "$name secret fixture"
  wait_for "$name restart fixture" docker exec "$NET-$name" sh -c 'test "$(docker inspect --format "{{.RestartCount}}" picus-flap)" -ge 1'
done
for suffix in 18 24; do
  wait_for "keepalived$suffix" docker exec "$NET-keepalived$suffix" sh -c 'grep -q "Entering MASTER" /var/log/keepalived.log'
done
fi

build_skillclient_test() {
  MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo:ro" -v "$WORK:/it" \
    -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
    -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
    -e CGO_ENABLED=0 golang:1.27-alpine "$@"
}

skip_except() {
  local allowed=$1 name excluded=()
  while IFS= read -r name; do
    if [[ $name != "$allowed" && $name =~ ^(Test|Example|Fuzz|Benchmark)[[:alnum:]_]*$ ]]; then
      excluded+=("$name")
    fi
  done < "$WORK/skillclient-tests.txt"
  local IFS='|'
  printf '^(%s)$' "${excluded[*]}"
}

test_env=(-e PICUS_IT_RECORD=/it-record/record.md)
local_pattern=${RUN%%/*}
docker_test_args=(-test.run '^TestITDockerLocal$')
keepalived_test_args=(-test.run '^TestITKeepalivedLocal$')
if [ "$ONLY" = s2a ] || [ "$ONLY" = s2b ]; then
  # Let Go interpret RUN, including its subtest and alternation syntax.
  build_skillclient_test sh -ec '
    go test -c -o /it/skillclient.test ./internal/skillclient/
    /it/skillclient.test -test.list . > /it/skillclient-tests.txt
  ' || fail "cannot prepare $ONLY tests"
  http_suite=TestITObservabilityHTTP
  if [ "$ONLY" = s2b ]; then
    http_suite=TestITS2B
    test_env+=("${s2b_env[@]}")
  fi
  http_test=(/it/skillclient.test -test.count=1 -test.run "$RUN" -test.skip "$(skip_except "$http_suite")")
  docker_test_args=(-test.run "$RUN" -test.skip "$(skip_except TestITDockerLocal)")
  keepalived_test_args=(-test.run "$RUN" -test.skip "$(skip_except TestITKeepalivedLocal)")
else
  http_test=(go test -count=1 -p 1 -run "$RUN" ./internal/skillclient/ ./internal/edge/ ./internal/skillops/ ./internal/skilltool/)
  test_env+=(
    -e PICUS_IT_REDIS6_ADDR=redis6:6379 -e PICUS_IT_REDIS_ADDR=redis:6379 -e PICUS_IT_REDIS_PASSWORD=it-redis-pass
    -e PICUS_IT_REDIS_TLS_ADDR=redis-tls:6380 -e PICUS_IT_REDIS_CA=/it/ca.pem
    -e PICUS_IT_MYSQL57_ADDR=mysql57:3306 -e PICUS_IT_MYSQL_ADDR=mysql:3306
    -e PICUS_IT_MYSQL_USER=picus_ro -e PICUS_IT_MYSQL_PASSWORD=it-mysql-pass -e PICUS_IT_MYSQL_CA=/it/mysql-ca.pem
    -e PICUS_IT_POSTGRES13_ADDR=postgres13:5432 -e PICUS_IT_POSTGRES_ADDR=postgres:5432
    -e PICUS_IT_POSTGRES_USER=picus_ro -e PICUS_IT_POSTGRES_PASSWORD=it-pg-pass
    -e PICUS_IT_KAFKA_ZK_ADDR=kafka-zk:9092 -e PICUS_IT_KAFKA_ADDR=kafka:9092 -e PICUS_IT_KAFKA_SASL_ADDR=kafka:9094
    -e PICUS_IT_KAFKA_SASL_USER=picus -e PICUS_IT_KAFKA_SASL_PASSWORD=it-kafka-pass
    -e PICUS_IT_ZOOKEEPER_ADDR=zookeeper:2181
    -e PICUS_IT_TIDB_ADDR=tidb:4000 -e PICUS_IT_TIDB_USER=root -e PICUS_IT_PD_ADDR=pd:2379
    -e PICUS_IT_STARROCKS_ADDR=starrocks:9030
    -e PICUS_IT_MYSQL_ROOT_PASSWORD=it-root-pass -e PICUS_IT_POSTGRES_ROOT_USER=postgres -e PICUS_IT_POSTGRES_ROOT_PASSWORD=it-root-pass
    -e PICUS_IT_REDIS8_ADDR=redis8:6379 -e PICUS_IT_REDIS8_CLUSTER_ADDR=redis8-cluster:6379
    -e PICUS_IT_VALKEY8_ADDR=valkey8:6379 -e PICUS_IT_VALKEY9_ADDR=valkey9:6379
    -e PICUS_IT_MYSQL80_ADDR=mysql80:3306 -e PICUS_IT_MYSQL97_ADDR=mysql97:3306 -e PICUS_IT_MYSQL267_ADDR=mysql267:3306
    -e PICUS_IT_MARIADB114_ADDR=mariadb114:3306 -e PICUS_IT_MARIADB_GALERA_ADDR=mariadb-galera:3306
    -e PICUS_IT_MYSQL_GR_ADDR=mysql-gr:3306 -e PICUS_IT_PXC_ADDR="$PXC_ADDRESS"
    -e PICUS_IT_PROXYSQL_ADDR=proxysql:6032 -e PICUS_IT_PROXYSQL_USER=picus_stats -e PICUS_IT_PROXYSQL_PASSWORD=it-proxy-pass
    -e PICUS_IT_POSTGRES17_ADDR=postgres17:5432 -e PICUS_IT_POSTGRES18_ADDR=postgres18:5432
    -e PICUS_IT_POSTGRES16_STANDBY_ADDR=postgres16-standby:5432
    -e PICUS_IT_KAFKA41_ADDR=kafka41:9092
    -e PICUS_IT_ZOOKEEPER_SRVR_ADDR=zookeeper-srvr:2181 -e PICUS_IT_ZOOKEEPER_ADMIN_ADDR=zookeeper-srvr:8080
    -e PICUS_IT_TIDB85_ADDR=tidb85:4000 -e PICUS_IT_PD85_ADDR=pd85:2379
    -e PICUS_IT_WITHOUT_TIKV="$WITHOUT_TIKV"
    -e PICUS_IT_STARROCKS40_ADDR=starrocks40:9030
  )
fi

if [ "$ONLY" != s2b ]; then
  test_env+=(
    -e PICUS_IT_PROMETHEUS2_ADDR=prometheus2:9090 -e PICUS_IT_PROMETHEUS3_ADDR=prometheus3:9090
    -e PICUS_IT_ALERTMANAGER25_ADDR=alertmanager25:9093 -e PICUS_IT_ALERTMANAGER28_ADDR=alertmanager28:9093
    -e PICUS_IT_GRAFANA9_ADDR=grafana9:3000 -e PICUS_IT_GRAFANA11_ADDR=grafana11:3000
    -e PICUS_IT_GRAFANA_USER=admin -e PICUS_IT_GRAFANA_PASSWORD=picus-it-grafana
    -e PICUS_IT_LOKI29_ADDR=loki29:3100 -e PICUS_IT_LOKI34_ADDR=loki34:3100
    -e PICUS_IT_TEMPO23_ADDR=tempo23:3200 -e PICUS_IT_TEMPO27_ADDR=tempo27:3200
    -e PICUS_IT_OTEL96_ADDR=otel96:8888 -e PICUS_IT_OTEL158_ADDR=otel158:8888
    -e PICUS_IT_OTEL96_HEALTH_ADDR=otel96:13133 -e PICUS_IT_OTEL158_HEALTH_ADDR=otel158:13133
    -e PICUS_IT_OTEL96_ZPAGES_ADDR=otel96:55679 -e PICUS_IT_OTEL158_ZPAGES_ADDR=otel158:55679
  )
fi

run_skillclient_http() {
  MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo" -v "$WORK:/it:ro" -v "$WORK/record:/it-record" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
    -w /repo/server -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
    "$@" golang:1.27-alpine "${http_test[@]}"
}
status=0
if [ "$ONLY" != s2b ] || [ "${#s2b_env[@]}" -gt 0 ]; then
  run_skillclient_http "${test_env[@]}"
  status=$?
fi
if [ "$ONLY" = s2b ]; then
  # 搜索集群和 RabbitMQ 每次只留一个容器，复用已准备好的测试程序。
  for n in $s2b_base_names; do docker rm -fv "$NET-$n" >/dev/null 2>&1; done
  for fixture in \
    'es717 ES717 elasticsearch docker.elastic.co/elasticsearch/elasticsearch:7.17.28' \
    'es819 ES819 elasticsearch docker.elastic.co/elasticsearch/elasticsearch:8.19.5' \
    'os13 OPENSEARCH13 opensearch opensearchproject/opensearch:1.3.20' \
    'os219 OPENSEARCH219 opensearch opensearchproject/opensearch:2.19.3' \
    'rabbit38 RABBITMQ38 rabbitmq 3.8' \
    'rabbit312 RABBITMQ312 rabbitmq 3.12' \
    'rabbit41 RABBITMQ41 rabbitmq 4.1'; do
    read -r name env flavor image <<< "$fixture"
    fixture_env=(-e PICUS_IT_RECORD=/it-record/record.md)
    if [ "$flavor" = rabbitmq ]; then
      s2b_has_group rabbitmq || continue
      start_s2b_rabbit "$name" "$image"
      fixture_env+=(-e "PICUS_IT_${env}_ADDR=$name:15672" -e PICUS_IT_RABBITMQ_USER=it-mon -e PICUS_IT_RABBITMQ_PASSWORD=it-rabbit-monitor)
    else
      s2b_has_group es || continue
      start_s2b_search "$name" "$image" "$flavor"
      fixture_env+=(-e "PICUS_IT_${env}_ADDR=$name:9200")
      if [ "$name" = es819 ]; then
        fixture_env+=(-e PICUS_IT_ES819_USER=it_monitor -e PICUS_IT_ES819_PASSWORD=it-monitor-pass)
      fi
    fi
    run_skillclient_http "${fixture_env[@]}" || status=1
    docker rm -fv "$NET-$name" >/dev/null 2>&1 || fail "cannot remove $name"
  done

  if s2b_has_group nacos; then
    for fixture in 'nacos14 NACOS14 1.4.7' 'nacos24 NACOS24 2.4.3' 'nacos30 NACOS30 3.0.3'; do
      read -r name env version <<< "$fixture"
      start_s2b_nacos "$name" "$version"
      run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
        -e "PICUS_IT_${env}_ADDR=$name:8848" -e "PICUS_IT_${env}_PASSWORD=$s2b_nacos_token" || status=1
      docker rm -fv "$NET-$name" >/dev/null 2>&1 || fail "cannot remove $name"
    done
  fi
  if s2b_has_group eureka; then
    for fixture in 'eureka110 EUREKA110 2.7.18 2021.0.9' 'eureka20 EUREKA20 3.3.5 2023.0.3'; do
      read -r name env boot cloud <<< "$fixture"
      start_s2b_eureka "$name" "$boot" "$cloud"
      fixture_env=(-e PICUS_IT_RECORD=/it-record/record.md -e "PICUS_IT_${env}_ADDR=$name:8761")
      if [ "$name" = eureka20 ]; then
        fixture_env+=(-e PICUS_IT_EUREKA20_USER=it-eureka -e PICUS_IT_EUREKA20_PASSWORD=it-eureka-pass)
      fi
      run_skillclient_http "${fixture_env[@]}" || status=1
      docker rm -fv "$NET-$name" >/dev/null 2>&1 || fail "cannot remove $name"
    done
  fi
  if s2b_has_group ds; then
    for fixture in 'ds31 DS31 3.1.9' 'ds32 DS32 3.2.2' 'ds33 DS33 3.3.2'; do
      read -r name env version <<< "$fixture"
      start_s2b_ds "$name" "$version"
      run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
        -e "PICUS_IT_${env}_ADDR=$name:12345" -e "PICUS_IT_${env}_PASSWORD=$s2b_ds_token" || status=1
      docker rm -fv "$NET-$name" >/dev/null 2>&1 || fail "cannot remove $name"
    done
  fi

  if s2b_has_group router; then
    start_s2b_router_backend
    for fixture in \
      'MYSQLROUTER80 mysql/mysql-router:8.0' \
      'MYSQLROUTER84 container-registry.oracle.com/mysql/community-router:8.4' \
      'MYSQLROUTER95 container-registry.oracle.com/mysql/community-router:9.5'; do
      read -r env image <<< "$fixture"
      start_s2b_router "$image"
      run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
        -e "PICUS_IT_${env}_ADDR=router:8080" -e "PICUS_IT_${env}_USER=it-mon" \
        -e "PICUS_IT_${env}_PASSWORD=it-monpass" || status=1
      if [ "$env" = MYSQLROUTER95 ]; then
        docker stop "$NET-router-mysql" >/dev/null || fail "cannot stop Router backend"
        wait_for "Router route without backends" router_health_matches false 500
        run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
          -e PICUS_IT_MYSQLROUTER95_DOWN_ADDR=router:8080 -e PICUS_IT_MYSQLROUTER95_DOWN_USER=it-mon \
          -e PICUS_IT_MYSQLROUTER95_DOWN_PASSWORD=it-monpass || status=1
      fi
      docker rm -fv "$NET-router-client" "$NET-router" >/dev/null 2>&1 || fail "cannot remove Router fixtures"
    done
    docker rm -fv "$NET-router-mysql" >/dev/null 2>&1 || fail "cannot remove Router backend"
  fi

  if s2b_has_group orchestrator; then
    mkdir -p "$WORK/s2b"
    start_s2b_orchestrator_mysql
    # 3.2.4 沿用现有夹具验证使用的 latest 标签。
    for fixture in 'ORCHESTRATOR31 openarkcode/orchestrator:v3.1.4' 'ORCHESTRATOR32 openarkcode/orchestrator:latest'; do
      read -r env image <<< "$fixture"
      start_s2b_orchestrator "$image"
      run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
        -e "PICUS_IT_${env}_ADDR=orchestrator:3000" -e "PICUS_IT_${env}_USER=readonly" \
        -e "PICUS_IT_${env}_PASSWORD=it-readonly" || status=1
      docker rm -fv "$NET-orchestrator" >/dev/null 2>&1 || fail "cannot remove Orchestrator"
    done
  fi

  if s2b_has_group galera; then
    for fixture in 'galera106 GALERA106 10.6' 'galera114 GALERA114 11.4' 'pxc80 PXC80 8.0'; do
      read -r name env version <<< "$fixture"
      start_s2b_galera "$name" "$version"
      run_skillclient_http -e PICUS_IT_RECORD=/it-record/record.md \
        -e "PICUS_IT_${env}_ADDR=$name:3306" -e "PICUS_IT_${env}_USER=picus_ro" \
        -e "PICUS_IT_${env}_PASSWORD=it-mysql-pass" || status=1
      docker rm -fv "$NET-$name" >/dev/null 2>&1 || fail "cannot remove $name"
    done
  fi
fi
# Local fixtures produce their own evidence even when HTTP assertions fail.
if [[ $ONLY != s2a && $ONLY != s2b && ( TestITDockerLocal =~ $local_pattern || TestITKeepalivedLocal =~ $local_pattern ) ]]; then
  build_skillclient_test go test -c -o /it/skillclient.test ./internal/skillclient/ || status=1
fi
if [[ $ONLY != s2b && -f "$WORK/skillclient.test" && ( $ONLY = s2a || TestITDockerLocal =~ $local_pattern ) ]]; then
  for series in 20 27; do
    MSYS_NO_PATHCONV=1 docker run --rm --network none -v "$NET-docker$series-run:/var/run:ro" \
      -v "$WORK/skillclient.test:/skillclient.test:ro" -v "$WORK/record:/it-record" \
      -e PICUS_IT_DOCKER_SERIES="$series" -e PICUS_IT_RECORD=/it-record/record.md \
      alpine:3.20 /skillclient.test "${docker_test_args[@]}" -test.count=1 || status=1
  done
fi
if [[ $ONLY != s2b && -f "$WORK/skillclient.test" && ( $ONLY = s2a || TestITKeepalivedLocal =~ $local_pattern ) ]]; then
  for fixture in 18:1.3 24:2.2; do
    suffix=${fixture%:*}
    series=${fixture#*:}
    MSYS_NO_PATHCONV=1 docker cp "$WORK/skillclient.test" "$NET-keepalived$suffix:/skillclient.test" &&
      MSYS_NO_PATHCONV=1 docker exec -e PICUS_IT_KEEPALIVED_SERIES="$series" -e PICUS_IT_RECORD=/it-record/record.md \
        "$NET-keepalived$suffix" /skillclient.test "${keepalived_test_args[@]}" -test.count=1 || status=1
  done
fi
{
  echo "| 组件 | 版本 | 操作 | 变体 | 结果 | 故障复现 |"
  echo "|---|---|---|---|---|---|"
  cat "$WORK/record/record.md"
} > "$RECORD_OUT"
echo "verification record: $RECORD_OUT"
exit $status
