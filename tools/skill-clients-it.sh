#!/usr/bin/env bash
# Integration tests of the Edge's native skill-tool clients against real servers: Redis 7 (with and
# without TLS), MySQL 8.4 (its own self-signed certificates), PostgreSQL 16, Kafka 3.9 (PLAINTEXT and
# SASL PLAIN / SCRAM-SHA-256) and ZooKeeper 3.9, each in a throwaway container on a private network.
# The tests themselves skip without the PICUS_IT_* variables this script sets.
# Go runs in a container, as in tools/gate.sh, so the host only needs Docker.
# Usage: tools/skill-clients-it.sh [go test -run pattern]
set -u
ROOT=$(git rev-parse --show-toplevel) || exit 2
cd "$ROOT" || exit 2
RUN=${1:-.}
NET=picus-it-$$
WORK=$(mktemp -d "${TMPDIR:-/tmp}/picus-it.XXXXXX") || exit 2
NAMES="redis redis-tls mysql postgres kafka zookeeper"
cleanup() {
  for n in $NAMES; do docker rm -fv "$NET-$n" >/dev/null 2>&1; done
  docker network rm "$NET" >/dev/null 2>&1
  rm -rf "$WORK"
}
trap cleanup EXIT
fail() { echo "skill-clients-it: $*" >&2; exit 1; }
wait_for() {  # wait_for <what> <command...>
  local what=$1; shift
  for _ in $(seq 1 90); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done
  fail "$what did not become ready"
}

docker network create "$NET" >/dev/null || fail "cannot create the network"

# A CA and a server certificate for the Redis TLS port. The certificate names the container, but the
# tests also cover a check of the chain alone (tls: verify with ca_file).
MSYS_NO_PATHCONV=1 docker run --rm -v "$WORK:/c" alpine:3.20 sh -c '
  apk add --no-cache openssl >/dev/null && cd /c &&
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=picus-it-ca" -keyout ca.key -out ca.pem 2>/dev/null &&
  openssl req -newkey rsa:2048 -nodes -subj "/CN=redis-tls" -keyout redis.key -out redis.csr 2>/dev/null &&
  printf "subjectAltName=DNS:'"$NET"'-redis-tls\n" > san.ext &&
  openssl x509 -req -in redis.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 2 -extfile san.ext -out redis.pem 2>/dev/null &&
  chmod 644 *' || fail "cannot make certificates"

docker run -d --name "$NET-redis" --network "$NET" redis:7 redis-server --requirepass it-redis-pass >/dev/null || fail "redis"
MSYS_NO_PATHCONV=1 docker run -d --name "$NET-redis-tls" --network "$NET" -v "$WORK:/tls:ro" redis:7 redis-server --port 0 --tls-port 6380 \
  --tls-cert-file /tls/redis.pem --tls-key-file /tls/redis.key --tls-ca-cert-file /tls/ca.pem --tls-auth-clients no \
  --requirepass it-redis-pass >/dev/null || fail "redis-tls"
docker run -d --name "$NET-mysql" --network "$NET" -e MYSQL_ROOT_PASSWORD=it-root-pass mysql:8.4 >/dev/null || fail "mysql"
docker run -d --name "$NET-postgres" --network "$NET" -e POSTGRES_PASSWORD=it-root-pass postgres:16 >/dev/null || fail "postgres"
docker run -d --name "$NET-zookeeper" --network "$NET" -e ZOO_4LW_COMMANDS_WHITELIST='*' zookeeper:3.9 >/dev/null || fail "zookeeper"

# Kafka in KRaft mode with a PLAINTEXT listener and a SASL_PLAINTEXT one taking PLAIN and SCRAM-SHA-256.
mkdir -p "$WORK/kafka"
cat > "$WORK/kafka/server.properties" <<EOF
process.roles=broker,controller
node.id=1
controller.quorum.voters=1@localhost:9093
listeners=PLAINTEXT://:9092,SASL://:9094,CONTROLLER://:9093
advertised.listeners=PLAINTEXT://$NET-kafka:9092,SASL://$NET-kafka:9094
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
MSYS_NO_PATHCONV=1 docker run -d --name "$NET-kafka" --network "$NET" -v "$WORK/kafka:/mnt/shared/config:ro" apache/kafka:3.9.1 >/dev/null || fail "kafka"

wait_for redis docker exec "$NET-redis" redis-cli -a it-redis-pass --no-auth-warning ping
wait_for mysql docker exec "$NET-mysql" mysql -uroot -pit-root-pass -e "SELECT 1"
wait_for postgres docker exec "$NET-postgres" pg_isready -U postgres
wait_for zookeeper docker exec "$NET-zookeeper" sh -c 'echo ruok | nc -w 2 localhost 2181 | grep -q imok'
wait_for kafka docker exec "$NET-kafka" /opt/kafka/bin/kafka-broker-api-versions.sh --bootstrap-server localhost:9092

# Read-only accounts, as the deployment guide recommends.
docker exec "$NET-mysql" mysql -uroot -pit-root-pass -e "CREATE USER 'picus_ro'@'%' IDENTIFIED BY 'it-mysql-pass';
  GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'picus_ro'@'%'; GRANT SELECT ON sys.* TO 'picus_ro'@'%';
  GRANT SELECT ON performance_schema.* TO 'picus_ro'@'%';" || fail "mysql user"
docker cp "$NET-mysql:/var/lib/mysql/ca.pem" "$WORK/mysql-ca.pem" >/dev/null || fail "mysql ca"
docker exec "$NET-postgres" psql -U postgres -c "CREATE ROLE picus_ro LOGIN PASSWORD 'it-pg-pass'; GRANT pg_monitor TO picus_ro;" >/dev/null || fail "postgres user"
docker exec "$NET-kafka" /opt/kafka/bin/kafka-configs.sh --bootstrap-server localhost:9092 --alter \
  --add-config 'SCRAM-SHA-256=[iterations=4096,password=it-kafka-pass]' --entity-type users --entity-name picus >/dev/null || fail "kafka scram user"
chmod 644 "$WORK"/*.pem 2>/dev/null

MSYS_NO_PATHCONV=1 docker run --rm --network "$NET" -v "$ROOT:/repo" -v "$WORK:/it:ro" -v picus-gomod:/go/pkg/mod -v picus-gocache:/root/.cache/go-build \
  -w /repo/server -e GOPROXY="${GOPROXY:-https://goproxy.cn,direct}" -e GOFLAGS="-buildvcs=false -tags=$(cat "$ROOT/server/build.tags")" \
  -e PICUS_IT_REDIS_ADDR="$NET-redis:6379" -e PICUS_IT_REDIS_PASSWORD=it-redis-pass \
  -e PICUS_IT_REDIS_TLS_ADDR="$NET-redis-tls:6380" -e PICUS_IT_REDIS_CA=/it/ca.pem \
  -e PICUS_IT_MYSQL_ADDR="$NET-mysql:3306" -e PICUS_IT_MYSQL_USER=picus_ro -e PICUS_IT_MYSQL_PASSWORD=it-mysql-pass -e PICUS_IT_MYSQL_CA=/it/mysql-ca.pem \
  -e PICUS_IT_POSTGRES_ADDR="$NET-postgres:5432" -e PICUS_IT_POSTGRES_USER=picus_ro -e PICUS_IT_POSTGRES_PASSWORD=it-pg-pass \
  -e PICUS_IT_KAFKA_ADDR="$NET-kafka:9092" -e PICUS_IT_KAFKA_SASL_ADDR="$NET-kafka:9094" \
  -e PICUS_IT_KAFKA_SASL_USER=picus -e PICUS_IT_KAFKA_SASL_PASSWORD=it-kafka-pass \
  -e PICUS_IT_ZOOKEEPER_ADDR="$NET-zookeeper:2181" \
  golang:1.24-alpine sh -c "go test -count=1 -p 1 -run '$RUN' ./internal/skillclient/ ./internal/edge/"
