#!/usr/bin/env bash
# Integration tests of the Edge's native skill-tool clients against real servers, two major versions
# of each where the operations differ: Redis 6 and 7 (7 also with TLS), MySQL 5.7 and 8.4 (8.4 with
# its own self-signed certificates), PostgreSQL 13 and 16, Kafka in ZooKeeper mode (Confluent 7.7,
# Kafka 3.7) and in KRaft mode (Kafka 3.9, PLAINTEXT and SASL PLAIN / SCRAM-SHA-256), ZooKeeper 3.9,
# TiDB 7.5 (standalone), PD 7.5, StarRocks 3.3 (all-in-one) and Doris 2.1 (one FE, one BE). Each runs in a throwaway container on a private network; the
# tests skip without the PICUS_IT_* variables this script sets.
# Added images typically need approximately 15–25 GiB unpacked, depending on platform and shared layers.
# Ephemeral containers and their volumes are removed. Images are left for the operator.
# Go runs in a container, as in tools/gate.sh, so the host only needs Docker.
# Usage: tools/skill-clients-it.sh [go test -run pattern]
# Set SKIP_DORIS=1 to skip Doris 2.1 and 3.0 when the Docker host's vm.max_map_count is below 2000000.
# Set WAIT_SECONDS to change the readiness retry limit (default 300, with a one-second delay).
# Set WITH_TIKV=1 to run the TiDB/PD matrix with one TiKV per version.
# The verification record (one table row per operation, variant and version) is written to
# skill-clients-record.md in the current directory.
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2
RUN=${1:-.}
SKIP_DORIS=${SKIP_DORIS:-0}
WAIT_SECONDS=${WAIT_SECONDS:-300}
WITH_TIKV=${WITH_TIKV:-0}
NET=picus-it-$$
WORK=$(mktemp -d "${TMPDIR:-/tmp}/picus-it.XXXXXX") || exit 2
NAMES="redis6 redis redis-tls mysql57 mysql postgres13 postgres zookeeper kafka-zk-zookeeper kafka-zk kafka tidb pd starrocks doris-fe doris-be redis8 redis8-cluster valkey8 valkey9 mysql80 mysql97 mysql267 mysql-gr mariadb114 mariadb-galera pxc proxysql postgres17 postgres18 postgres16-standby postgres16-cascade zookeeper-srvr kafka41 tidb85 pd85 starrocks40 doris30-fe doris30-be"
WITHOUT_TIKV=1
if [ "$WITH_TIKV" = 1 ]; then
  WITHOUT_TIKV=0
  NAMES="$NAMES tikv tikv85"
fi
if [ "$SKIP_DORIS" = 1 ]; then
  NAMES=${NAMES/ doris-fe doris-be/}
  NAMES=${NAMES/ doris30-fe doris30-be/}
fi
RECORD_OUT=$(pwd)/skill-clients-record.md
cleanup() {
  for n in $NAMES; do docker rm -fv "$NET-$n" >/dev/null 2>&1; done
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

# StarRocks all-in-one (FE and BE in one container) and Doris with one FE and one BE. Doris's BE
# needs vm.max_map_count >= 2000000 on the Docker host.
run starrocks starrocks/allin1-ubuntu:3.3.9
if [ "$SKIP_DORIS" != 1 ]; then
  run doris-fe -e FE_SERVERS=fe1:doris-fe:9010 -e FE_ID=1 apache/doris:fe-2.1.7
  run doris-be -e FE_SERVERS=fe1:doris-fe:9010 -e BE_ADDR=doris-be:9050 apache/doris:be-2.1.7
fi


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
if [ "$SKIP_DORIS" != 1 ]; then
  # https://hub.docker.com/r/apache/doris — 待确认：3.0.8 FE/BE 标签与宿主架构兼容。
  run doris30-fe -e FE_SERVERS=fe1:doris30-fe:9010 -e FE_ID=1 apache/doris:fe-3.0.8
  run doris30-be -e FE_SERVERS=fe1:doris30-fe:9010 -e BE_ADDR=doris30-be:9050 apache/doris:be-3.0.8
fi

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
if [ "$SKIP_DORIS" != 1 ]; then
  wait_for doris30-fe docker exec "$NET-doris30-fe" sh -c 'mysql -h127.0.0.1 -P9030 -uroot -e "SHOW BACKENDS" | grep -q true'
fi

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
if [ "$SKIP_DORIS" != 1 ]; then
  wait_for doris-fe docker exec "$NET-doris-fe" sh -c 'mysql -h127.0.0.1 -P9030 -uroot -e "SELECT 1"'
fi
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

mkdir -p "$WORK/record" && : > "$WORK/record/record.md"
DORIS_ENV=()
if [ "$SKIP_DORIS" != 1 ]; then
  DORIS_ENV=(-e PICUS_IT_DORIS_ADDR=doris-fe:9030 -e PICUS_IT_DORIS30_ADDR=doris30-fe:9030)
fi
MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo" -v "$WORK:/it:ro" -v "$WORK/record:/it-record" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
  -e PICUS_IT_REDIS6_ADDR=redis6:6379 -e PICUS_IT_REDIS_ADDR=redis:6379 -e PICUS_IT_REDIS_PASSWORD=it-redis-pass \
  -e PICUS_IT_REDIS_TLS_ADDR=redis-tls:6380 -e PICUS_IT_REDIS_CA=/it/ca.pem \
  -e PICUS_IT_MYSQL57_ADDR=mysql57:3306 -e PICUS_IT_MYSQL_ADDR=mysql:3306 \
  -e PICUS_IT_MYSQL_USER=picus_ro -e PICUS_IT_MYSQL_PASSWORD=it-mysql-pass -e PICUS_IT_MYSQL_CA=/it/mysql-ca.pem \
  -e PICUS_IT_POSTGRES13_ADDR=postgres13:5432 -e PICUS_IT_POSTGRES_ADDR=postgres:5432 \
  -e PICUS_IT_POSTGRES_USER=picus_ro -e PICUS_IT_POSTGRES_PASSWORD=it-pg-pass \
  -e PICUS_IT_KAFKA_ZK_ADDR=kafka-zk:9092 -e PICUS_IT_KAFKA_ADDR=kafka:9092 -e PICUS_IT_KAFKA_SASL_ADDR=kafka:9094 \
  -e PICUS_IT_KAFKA_SASL_USER=picus -e PICUS_IT_KAFKA_SASL_PASSWORD=it-kafka-pass \
  -e PICUS_IT_ZOOKEEPER_ADDR=zookeeper:2181 \
  -e PICUS_IT_TIDB_ADDR=tidb:4000 -e PICUS_IT_TIDB_USER=root -e PICUS_IT_PD_ADDR=pd:2379 \
  -e PICUS_IT_STARROCKS_ADDR=starrocks:9030 \
  -e PICUS_IT_MYSQL_ROOT_PASSWORD=it-root-pass -e PICUS_IT_POSTGRES_ROOT_USER=postgres -e PICUS_IT_POSTGRES_ROOT_PASSWORD=it-root-pass \
  -e PICUS_IT_REDIS8_ADDR=redis8:6379 -e PICUS_IT_REDIS8_CLUSTER_ADDR=redis8-cluster:6379 \
  -e PICUS_IT_VALKEY8_ADDR=valkey8:6379 -e PICUS_IT_VALKEY9_ADDR=valkey9:6379 \
  -e PICUS_IT_MYSQL80_ADDR=mysql80:3306 -e PICUS_IT_MYSQL97_ADDR=mysql97:3306 -e PICUS_IT_MYSQL267_ADDR=mysql267:3306 \
  -e PICUS_IT_MARIADB114_ADDR=mariadb114:3306 -e PICUS_IT_MARIADB_GALERA_ADDR=mariadb-galera:3306 \
  -e PICUS_IT_MYSQL_GR_ADDR=mysql-gr:3306 -e PICUS_IT_PXC_ADDR="$PXC_ADDRESS" \
  -e PICUS_IT_PROXYSQL_ADDR=proxysql:6032 -e PICUS_IT_PROXYSQL_USER=picus_stats -e PICUS_IT_PROXYSQL_PASSWORD=it-proxy-pass \
  -e PICUS_IT_POSTGRES17_ADDR=postgres17:5432 -e PICUS_IT_POSTGRES18_ADDR=postgres18:5432 \
  -e PICUS_IT_POSTGRES16_STANDBY_ADDR=postgres16-standby:5432 \
  -e PICUS_IT_KAFKA41_ADDR=kafka41:9092 \
  -e PICUS_IT_ZOOKEEPER_SRVR_ADDR=zookeeper-srvr:2181 -e PICUS_IT_ZOOKEEPER_ADMIN_ADDR=zookeeper-srvr:8080 \
  -e PICUS_IT_TIDB85_ADDR=tidb85:4000 -e PICUS_IT_PD85_ADDR=pd85:2379 \
  -e PICUS_IT_WITHOUT_TIKV="$WITHOUT_TIKV" \
  -e PICUS_IT_STARROCKS40_ADDR=starrocks40:9030 \
  ${DORIS_ENV[@]+"${DORIS_ENV[@]}"} \
  -e PICUS_IT_RECORD=/it-record/record.md \
  golang:1.24-alpine sh -c "go test -count=1 -p 1 -run '$RUN' ./internal/skillclient/ ./internal/edge/ ./internal/skillops/ ./internal/skilltool/"
status=$?
{
  echo "| 组件 | 版本 | 操作 | 变体 | 结果 | 故障复现 |"
  echo "|---|---|---|---|---|---|"
  cat "$WORK/record/record.md"
  if [ "$SKIP_DORIS" = 1 ]; then
    printf '\nDoris：已跳过，原因：宿主 vm.max_map_count 低于 2000000\n'
  fi
} > "$RECORD_OUT"
echo "verification record: $RECORD_OUT"
exit $status
