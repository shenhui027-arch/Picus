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
WORK=$(mktemp -d "${TMPDIR:-/tmp}/picus-it.XXXXXX") || exit 2
NAMES="prometheus2 prometheus3 alertmanager25 alertmanager28 grafana9 grafana11 loki29 loki34 tempo23 tempo27 otel96 otel158 docker20 docker27 keepalived18 keepalived24"
if [ "$ONLY" != s2a ]; then
  NAMES="redis6 redis redis-tls mysql57 mysql postgres13 postgres zookeeper kafka-zk-zookeeper kafka-zk kafka tidb pd starrocks redis8 redis8-cluster valkey8 valkey9 mysql80 mysql97 mysql267 mysql-gr mariadb114 mariadb-galera pxc proxysql postgres17 postgres18 postgres16-standby postgres16-cascade zookeeper-srvr kafka41 tidb85 pd85 starrocks40 $NAMES"
  WITHOUT_TIKV=1
  if [ "$WITH_TIKV" = 1 ]; then
    WITHOUT_TIKV=0
    NAMES="$NAMES tikv tikv85"
  fi
fi
RECORD_OUT=$(pwd)/skill-clients-record.md
cleanup() {
  for n in $NAMES; do docker rm -fv "$NET-$n" >/dev/null 2>&1; done
  docker volume rm "$NET-docker20-run" "$NET-docker27-run" >/dev/null 2>&1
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

docker network create "$NET" >/dev/null || fail "cannot create the network"

# Legacy fixtures, including their certificates and readiness checks.
if [ "$ONLY" != s2a ]; then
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
# https://mariadb.com/docs/galera-cluster/galera-cluster-quickstart-guides/mariadb-galera-cluster-guide
# 待确认：11.4 镜像内 provider 路径和初始化期间的 wsrep 启动顺序。
run mariadb-galera -e MARIADB_ROOT_PASSWORD=it-root-pass -e MARIADB_ROOT_HOST=% mariadb:11.4 \
  --wsrep-on=ON --wsrep-provider=/usr/lib/galera/libgalera_smm.so \
  --wsrep-cluster-name=picus-it --wsrep-cluster-address=gcomm:// --wsrep-new-cluster \
  --binlog-format=ROW --innodb-autoinc-lock-mode=2

PXC_ADDRESS=
# https://docs.percona.com/percona-xtradb-cluster/8.0/docker.html
if docker pull --platform linux/amd64 percona/percona-xtradb-cluster:8.0 >/dev/null; then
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
  run pxc --platform linux/amd64 -e MYSQL_ROOT_PASSWORD=it-root-pass -e MYSQL_ROOT_HOST=% -e CLUSTER_NAME=picus-it \
    -v "$WORK/pxc/cert:/cert" -v "$WORK/pxc/config:/etc/percona-xtradb-cluster.conf.d" \
    percona/percona-xtradb-cluster:8.0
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

build_skillclient_test() {
  MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo:ro" -v "$WORK:/it" \
    -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build -w /repo/server \
    -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
    -e CGO_ENABLED=0 golang:1.24-alpine "$@"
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
if [ "$ONLY" = s2a ]; then
  # Let Go interpret RUN, including its subtest and alternation syntax.
  build_skillclient_test sh -ec '
    go test -c -o /it/skillclient.test ./internal/skillclient/
    /it/skillclient.test -test.list . > /it/skillclient-tests.txt
  ' || fail "cannot prepare s2a tests"
  http_test=(/it/skillclient.test -test.count=1 -test.run "$RUN" -test.skip "$(skip_except TestITObservabilityHTTP)")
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

MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo" -v "$WORK:/it:ro" -v "$WORK/record:/it-record" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
  "${test_env[@]}" \
  -e PICUS_IT_PROMETHEUS2_ADDR=prometheus2:9090 -e PICUS_IT_PROMETHEUS3_ADDR=prometheus3:9090 \
  -e PICUS_IT_ALERTMANAGER25_ADDR=alertmanager25:9093 -e PICUS_IT_ALERTMANAGER28_ADDR=alertmanager28:9093 \
  -e PICUS_IT_GRAFANA9_ADDR=grafana9:3000 -e PICUS_IT_GRAFANA11_ADDR=grafana11:3000 \
  -e PICUS_IT_GRAFANA_USER=admin -e PICUS_IT_GRAFANA_PASSWORD=picus-it-grafana \
  -e PICUS_IT_LOKI29_ADDR=loki29:3100 -e PICUS_IT_LOKI34_ADDR=loki34:3100 \
  -e PICUS_IT_TEMPO23_ADDR=tempo23:3200 -e PICUS_IT_TEMPO27_ADDR=tempo27:3200 \
  -e PICUS_IT_OTEL96_ADDR=otel96:8888 -e PICUS_IT_OTEL158_ADDR=otel158:8888 \
  -e PICUS_IT_OTEL96_HEALTH_ADDR=otel96:13133 -e PICUS_IT_OTEL158_HEALTH_ADDR=otel158:13133 \
  -e PICUS_IT_OTEL96_ZPAGES_ADDR=otel96:55679 -e PICUS_IT_OTEL158_ZPAGES_ADDR=otel158:55679 \
  golang:1.24-alpine "${http_test[@]}"
status=$?
# Local fixtures produce their own evidence even when HTTP assertions fail.
if [[ $ONLY != s2a && ( TestITDockerLocal =~ $local_pattern || TestITKeepalivedLocal =~ $local_pattern ) ]]; then
  build_skillclient_test go test -c -o /it/skillclient.test ./internal/skillclient/ || status=1
fi
if [[ -f "$WORK/skillclient.test" && ( $ONLY = s2a || TestITDockerLocal =~ $local_pattern ) ]]; then
  for series in 20 27; do
    MSYS_NO_PATHCONV=1 docker run --rm --network none -v "$NET-docker$series-run:/var/run:ro" \
      -v "$WORK/skillclient.test:/skillclient.test:ro" -v "$WORK/record:/it-record" \
      -e PICUS_IT_DOCKER_SERIES="$series" -e PICUS_IT_RECORD=/it-record/record.md \
      alpine:3.20 /skillclient.test "${docker_test_args[@]}" -test.count=1 || status=1
  done
fi
if [[ -f "$WORK/skillclient.test" && ( $ONLY = s2a || TestITKeepalivedLocal =~ $local_pattern ) ]]; then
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
