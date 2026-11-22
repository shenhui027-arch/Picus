//go:build linux

package skillclient

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"
	"github.com/jackc/pgx/v5"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

// All mutations below are isolated fixture setup. The assertions use the native operation path
// with the separately configured diagnostic account.
func prepareITOperation(t *testing.T, target func() *Target, op skillops.Op, raw Detected, arg string) func(string) bool {
	t.Helper()
	switch op.ID {
	case "mysql.global_status":
		return seedITMySQLConnections(t, target, op, raw)
	case "mysql.lock_waits", "tidb.lock_waits":
		if raw.Traits["cluster"] != "galera" && raw.Traits["cluster"] != "group-replication" {
			return seedITMySQLLock(t, target)
		}
	case "mysql.deadlocks":
		if raw.Traits["cluster"] == "none" && raw.Traits["flavor"] == "mysql" {
			return seedITMySQLDeadlock(t, target, op, raw)
		}
	case "mysql.replica_status":
		if strings.HasPrefix(raw.Raw, "8.4") && raw.Traits["cluster"] != "group-replication" {
			return seedITReplicaFailure(t, target())
		}
	case "postgres.activity", "postgres.lock_waits":
		if raw.Traits["role"] != "standby" {
			return seedITPostgresWait(t, target(), op.Name)
		}
	case "redis.slowlog", "redis.latency":
		return seedITRedisSlowCommand(t, target(), op.Name)
	case "redis.info":
		if arg == "stats" {
			return seedITRedisEviction(t, target())
		}
	case "kafka.consumer_group_describe":
		return func(out string) bool {
			for _, field := range strings.Fields(out) {
				if n, err := strconv.Atoi(strings.TrimPrefix(field, "total_lag=")); strings.HasPrefix(field, "total_lag=") && err == nil {
					return n >= 3
				}
			}
			return false
		}
	case "zookeeper.four_letter":
		if arg == "cons" {
			return seedITZooKeeperConnections(t, target())
		}
	}
	return nil
}

// Empty results deliberately have no rendered headers. Check the wire metadata separately
// after the native operation succeeds, using the same role, dialect and projection.
func itCheckEmptySQLFields(t *testing.T, target *Target, op skillops.Op, raw Detected, input map[string]any, want []string) error {
	t.Helper()
	tool := op.Tool()
	values, err := skilltool.CheckArgs(tool, input)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(tool.TimeoutSeconds)*time.Second)
	defer cancel()
	_, _, _, err = RunOperation(op.Component, raw, tool.Op, values, func(call Call) error {
		request := call.Request.SQL
		var columns []string
		switch target.Info.Protocol {
		case skilltool.ProtocolMySQL:
			conn, err := connectMySQL(ctx, target)
			if err != nil {
				return err
			}
			defer conn.Close()
			if target.Component == "mysql" {
				if err := mysqlExec(conn, "SET SESSION TRANSACTION READ ONLY"); err != nil {
					return err
				}
			}
			result := new(mysql.Result)
			defer result.Close()
			err = conn.ExecuteSelectStreaming(request.Statement, result, func([]mysql.FieldValue) error {
				return nil
			}, func(result *mysql.Result) error {
				for _, field := range result.Fields {
					columns = append(columns, string(field.Name))
				}
				columns, _ = mysqlOutputColumns(columns, request.Columns)
				return nil
			})
			if err != nil {
				return err
			}
		case skilltool.ProtocolPostgres:
			conn, err := connectPostgres(ctx, target, request.Database)
			if err != nil {
				return err
			}
			defer conn.Close(ctx)
			result, err := postgresQuery(ctx, conn, request.Statement)
			if err != nil {
				return err
			}
			defer result.Close()
			for _, field := range result.FieldDescriptions() {
				columns = append(columns, field.Name)
			}
		}
		for _, field := range want {
			found := false
			for _, column := range columns {
				found = found || strings.EqualFold(field, column)
			}
			if !found {
				return fmt.Errorf("empty result missing wire field %s", field)
			}
		}
		return nil
	}, func(call Call) (string, error) {
		var checked strings.Builder
		err := itDriver(t, op.Component).Run(ctx, target, call, &checked)
		return checked.String(), err
	})
	return err
}

func itFixtureContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func itMySQLAdmin(t *testing.T, ctx context.Context, target *Target) *client.Conn {
	t.Helper()
	if target.Component == "mysql" {
		target.Username, target.Password = "root", itEnv(t, "PICUS_IT_MYSQL_ROOT_PASSWORD")
	}
	conn, err := connectMySQL(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func itMySQLExec(t *testing.T, conn *client.Conn, statement string) {
	t.Helper()
	if err := mysqlExec(conn, statement); err != nil {
		t.Fatalf("fixture SQL %s: %v", statement, err)
	}
}

func itMySQLThreadID(t *testing.T, conn *client.Conn) string {
	t.Helper()
	result, err := conn.Execute("SELECT CONNECTION_ID()")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	id, err := result.GetString(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func itMakeLockTable(t *testing.T, conn *client.Conn) {
	t.Helper()
	itMySQLExec(t, conn, "CREATE DATABASE IF NOT EXISTS picus_it")
	itMySQLExec(t, conn, "CREATE TABLE IF NOT EXISTS picus_it.lock_fixture (id INT PRIMARY KEY, counter INT NOT NULL) ENGINE=InnoDB")
	itMySQLExec(t, conn, "INSERT IGNORE INTO picus_it.lock_fixture VALUES (1, 0), (2, 0), (3, 0)")
}

func seedITMySQLConnections(t *testing.T, target func() *Target, op skillops.Op, raw Detected) func(string) bool {
	t.Helper()
	out, _, _, err := itOperation(t, target(), op, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := itNamedCounter(out, "Threads_connected")
	if before < 0 {
		t.Fatal("missing baseline Threads_connected")
	}
	ctx := itFixtureContext(t)
	const connections = 6
	for range connections {
		conn, err := connectMySQL(ctx, target())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
	}
	return func(out string) bool { return itNamedCounter(out, "Threads_connected") >= before+connections }
}

func seedITMySQLLock(t *testing.T, target func() *Target) func(string) bool {
	t.Helper()
	ctx := itFixtureContext(t)
	a, waiter := itMySQLAdmin(t, ctx, target()), itMySQLAdmin(t, ctx, target())
	itMakeLockTable(t, a)
	aID, bID := itMySQLThreadID(t, a), itMySQLThreadID(t, waiter)
	begin := "START TRANSACTION"
	component := target().Component
	if component == "tidb" {
		begin = "BEGIN PESSIMISTIC"
	}
	itMySQLExec(t, a, begin)
	itMySQLExec(t, a, "UPDATE picus_it.lock_fixture SET counter = counter + 1 WHERE id = 1")
	itMySQLExec(t, waiter, "SET SESSION innodb_lock_wait_timeout = 30")
	itMySQLExec(t, waiter, begin)
	done := make(chan error, 1)
	go func() {
		done <- mysqlExec(waiter, "UPDATE picus_it.lock_fixture SET counter = counter + 1 WHERE id = 1")
	}()
	t.Cleanup(func() {
		_ = mysqlExec(a, "ROLLBACK")
		select {
		case <-done:
			_ = mysqlExec(waiter, "ROLLBACK")
		case <-ctx.Done():
		}
	})
	return func(out string) bool {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Split(line, "\t")
			if component == "mysql" && len(fields) >= 4 && fields[1] == bID && fields[3] == aID {
				return true
			}
			if component == "tidb" && len(fields) == 3 && fields[0] != "trx_id" &&
				fields[0] != fields[1] && fields[0] != "" && fields[1] != "" {
				// The fixture is the only writer. TiDB reports transaction timestamps, not connection IDs.
				_, waitingErr := strconv.ParseUint(fields[0], 10, 64)
				_, blockingErr := strconv.ParseUint(fields[1], 10, 64)
				if waitingErr == nil && blockingErr == nil {
					return true
				}
			}
		}
		return false
	}
}

func seedITMySQLDeadlock(t *testing.T, target func() *Target, op skillops.Op, raw Detected) func(string) bool {
	t.Helper()
	ctx := itFixtureContext(t)
	a, b := itMySQLAdmin(t, ctx, target()), itMySQLAdmin(t, ctx, target())
	observer := itMySQLAdmin(t, ctx, target())
	itMakeLockTable(t, a)
	itMySQLExec(t, a, "SET GLOBAL innodb_monitor_enable = 'lock_deadlocks'")
	out, _, _, err := itOperation(t, target(), op, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := itNamedCounter(out, "lock_deadlocks")
	if before < 0 {
		t.Fatal("missing baseline lock_deadlocks")
	}
	lockFirst := "UPDATE picus_it.lock_fixture SET counter = counter + 1 WHERE id = 1"
	lockSecond := "UPDATE picus_it.lock_fixture SET counter = counter + 1 WHERE id = 2"
	for _, conn := range []*client.Conn{a, b} {
		itMySQLExec(t, conn, "SET SESSION innodb_lock_wait_timeout = 8")
		itMySQLExec(t, conn, "START TRANSACTION")
	}
	itMySQLExec(t, a, lockFirst)
	itMySQLExec(t, b, lockSecond)
	// MySQL 5.7 counts this two-way deadlock only if the victim was already
	// waiting. Make the transaction that joins the cycle heavier than the waiter.
	itMySQLExec(t, b, "UPDATE picus_it.lock_fixture SET counter = counter + 1 WHERE id = 3")
	waitQuery := "SELECT trx_state FROM information_schema.innodb_trx WHERE trx_mysql_thread_id = " +
		itMySQLThreadID(t, a) + " AND trx_state = 'LOCK WAIT'"
	aDone := make(chan error, 1)
	go func() {
		err := mysqlExec(a, lockSecond)
		_ = mysqlExec(a, "ROLLBACK")
		aDone <- err
		close(aDone)
	}()
	defer func() {
		_ = mysqlExec(b, "ROLLBACK")
		<-aDone
	}()
	waitDeadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-aDone:
			t.Fatalf("deadlock fixture: first transaction finished before the lock wait was observed: %v", err)
		default:
		}
		result, err := observer.Execute(waitQuery)
		if err != nil {
			t.Fatalf("deadlock fixture: query INNODB_TRX: %v", err)
		}
		waiting := result.RowNumber() > 0
		result.Close()
		if waiting {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatal("deadlock fixture: first transaction did not enter the lock wait")
		}
		// InnoDB refreshes the transaction snapshot only after more than 100 ms without a read.
		time.Sleep(150 * time.Millisecond)
	}
	bErr := mysqlExec(b, lockFirst)
	select {
	case aErr := <-aDone:
		victim, survivor := aErr, bErr
		if victim == nil {
			victim, survivor = bErr, aErr
		}
		var deadlock *mysql.MyError
		if survivor != nil || !errors.As(victim, &deadlock) || deadlock.Code != 1213 {
			t.Fatalf("fixture did not deadlock: a=%v b=%v", aErr, bErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return func(out string) bool { return itNamedCounter(out, "lock_deadlocks") > before }
}

func seedITReplicaFailure(t *testing.T, target *Target) func(string) bool {
	t.Helper()
	admin := itMySQLAdmin(t, itFixtureContext(t), target)
	// Use an unused loopback port in the disposable server to get an immediate TCP refusal.
	itMySQLExec(t, admin, "CHANGE REPLICATION SOURCE TO SOURCE_HOST='127.0.0.1', SOURCE_PORT=1, SOURCE_USER='picus_it', SOURCE_CONNECT_RETRY=1, SOURCE_RETRY_COUNT=1 FOR CHANNEL 'picus-it'")
	t.Cleanup(func() {
		_ = mysqlExec(admin, "STOP REPLICA FOR CHANNEL 'picus-it'")
		_ = mysqlExec(admin, "RESET REPLICA ALL FOR CHANNEL 'picus-it'")
	})
	itMySQLExec(t, admin, "START REPLICA IO_THREAD FOR CHANNEL 'picus-it'")
	return func(out string) bool {
		if strings.Contains(out, "Last_IO_Error:") {
			return false
		}
		for _, row := range strings.Split(out, "*************************** ") {
			if strings.Contains(row, "Channel_Name: picus-it\n") &&
				strings.Contains(row, "Last_IO_Errno: 2003\n") {
				return true
			}
		}
		return false
	}
}

func itNamedCounter(out, name string) int {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) >= 2 && strings.EqualFold(fields[0], name) {
			if n, err := strconv.Atoi(fields[1]); err == nil {
				return n
			}
		}
	}
	return -1
}

func itPostgresAdmin(t *testing.T, ctx context.Context, target *Target) *pgx.Conn {
	t.Helper()
	target.Username = itEnv(t, "PICUS_IT_POSTGRES_ROOT_USER")
	target.Password = itEnv(t, "PICUS_IT_POSTGRES_ROOT_PASSWORD")
	conn, err := connectPostgres(ctx, target, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, "SET default_transaction_read_only = off"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func seedITPostgresWait(t *testing.T, target *Target, operation string) func(string) bool {
	t.Helper()
	ctx := itFixtureContext(t)
	a := itPostgresAdmin(t, ctx, target)
	if _, err := a.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Exec(ctx, "SELECT pg_advisory_xact_lock(622401)"); err != nil {
		t.Fatal(err)
	}
	if operation == "activity" {
		return func(out string) bool {
			return strings.Contains(out, fmt.Sprintf("%d|idle in transaction|", a.PgConn().PID()))
		}
	}
	b, err := connectPostgres(ctx, target, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close(context.Background()) })
	done := make(chan error, 1)
	go func() {
		_, err := b.Exec(ctx, "SELECT pg_advisory_lock(622401)")
		done <- err
	}()
	t.Cleanup(func() {
		_, _ = a.Exec(ctx, "ROLLBACK")
		select {
		case <-done:
		case <-ctx.Done():
		}
	})
	return func(out string) bool {
		return strings.Contains(out, fmt.Sprintf("%d|{%d}|", b.PgConn().PID(), a.PgConn().PID()))
	}
}

func testITPostgresExtensionIdentity(t *testing.T, target func() *Target) {
	t.Helper()
	ctx := itFixtureContext(t)
	admin := itPostgresAdmin(t, ctx, target())
	for _, statement := range []string{
		"CREATE SCHEMA IF NOT EXISTS picus_it_fake_stats",
		"CREATE TABLE IF NOT EXISTS picus_it_fake_stats.pg_stat_statements (queryid bigint)",
		"GRANT USAGE ON SCHEMA picus_it_fake_stats TO public",
		"GRANT SELECT ON picus_it_fake_stats.pg_stat_statements TO public",
		"CREATE SCHEMA IF NOT EXISTS picus_it_stats",
		"CREATE EXTENSION IF NOT EXISTS pg_stat_statements WITH SCHEMA picus_it_stats",
		"GRANT USAGE ON SCHEMA picus_it_stats TO public",
	} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP SCHEMA picus_it_fake_stats CASCADE") })
	_, err := itDiagnostic(t, target(), map[string]any{"statement": "SELECT queryid FROM picus_it_fake_stats.pg_stat_statements LIMIT 1"})
	requireKind(t, err, KindConfig)
	var schema string
	err = admin.QueryRow(ctx, "SELECT nspname FROM pg_catalog.pg_namespace JOIN pg_catalog.pg_extension ON extnamespace = pg_namespace.oid WHERE extname = 'pg_stat_statements'").Scan(&schema)
	if err != nil {
		t.Fatal(err)
	}
	out, err := itDiagnostic(t, target(), map[string]any{
		"statement": "SELECT queryid, calls FROM " + schema + ".pg_stat_statements WHERE calls > 0 LIMIT 5",
	})
	if err != nil && strings.Contains(err.Error(), "shared_preload_libraries") {
		t.Skip("pg_stat_statements fixture is not preloaded")
	}
	if err != nil || !strings.Contains(out, "queryid") || !strings.Contains(out, "calls") {
		t.Fatalf("extension view query: %v, output=%q", err, out)
	}
}

func seedITRedisSlowCommand(t *testing.T, target *Target, operation string) func(string) bool {
	t.Helper()
	ctx := itFixtureContext(t)
	admin, err := newRedis(ctx, target, Call{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	for name, value := range map[string]string{"slowlog-log-slower-than": "1000", "latency-monitor-threshold": "1"} {
		old, err := admin.ConfigGet(ctx, name).Result()
		if err != nil {
			t.Fatal(err)
		}
		if err := admin.ConfigSet(ctx, name, value).Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = admin.ConfigSet(ctx, name, old[name]).Err() })
	}
	if err := admin.Do(ctx, "DEBUG", "SLEEP", "0.05").Err(); err != nil {
		t.Fatalf("Redis fixture must enable DEBUG on its private network: %v", err)
	}
	if operation == "latency" {
		return func(out string) bool { return strings.Contains(out, "command") }
	}
	return func(out string) bool {
		return strings.Contains(strings.ToLower(out), "cmd=debug") && !strings.Contains(out, "0.05")
	}
}

func seedITRedisEviction(t *testing.T, target *Target) func(string) bool {
	t.Helper()
	ctx := itFixtureContext(t)
	admin, err := newRedis(ctx, target, Call{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	stats, err := admin.Info(ctx, "stats").Result()
	if err != nil {
		t.Fatal(err)
	}
	before := itRedisCounter(stats, "evicted_keys")
	memory, err := admin.Info(ctx, "memory").Result()
	if err != nil {
		t.Fatal(err)
	}
	used := itRedisCounter(memory, "used_memory")
	if before < 0 || used < 0 {
		t.Fatal("missing Redis baseline counters")
	}
	for name, value := range map[string]string{"maxmemory": strconv.Itoa(used + 1024*1024), "maxmemory-policy": "allkeys-lru"} {
		old, err := admin.ConfigGet(ctx, name).Result()
		if err != nil {
			t.Fatal(err)
		}
		if err := admin.ConfigSet(ctx, name, value).Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = admin.ConfigSet(ctx, name, old[name]).Err() })
	}
	payload := strings.Repeat("x", 64*1024)
	for i := range 64 {
		if err := admin.Set(ctx, fmt.Sprintf("picus-it:evict:%d", i), payload, time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	return func(out string) bool { return itRedisCounter(out, "evicted_keys") > before }
}

func itRedisCounter(out, name string) int {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && key == name {
			if n, err := strconv.Atoi(value); err == nil {
				return n
			}
		}
	}
	return -1
}

func seedITZooKeeperConnections(t *testing.T, target *Target) func(string) bool {
	t.Helper()
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	ctx := itFixtureContext(t)
	const connections = 3
	for range connections {
		conn, err := dialer.DialContext(ctx, "tcp", target.Endpoints[0])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		// ConnectRequest: length, protocol, last zxid, timeout, session id, password and read-only flag.
		request := make([]byte, 49)
		binary.BigEndian.PutUint32(request[0:4], 45)
		binary.BigEndian.PutUint32(request[16:20], 30000)
		binary.BigEndian.PutUint32(request[28:32], 16)
		if _, err := conn.Write(request); err != nil {
			t.Fatal(err)
		}
		var length uint32
		if err := binary.Read(conn, binary.BigEndian, &length); err != nil {
			t.Fatal(err)
		}
		if length < 16 || length > 256 {
			t.Fatalf("invalid ZooKeeper connect response: %d", length)
		}
		response := make([]byte, length)
		if _, err := io.ReadFull(conn, response); err != nil || binary.BigEndian.Uint64(response[8:16]) == 0 {
			t.Fatalf("ZooKeeper session not established: %v", err)
		}
		_ = conn.SetDeadline(time.Time{})
	}
	return func(out string) bool { return strings.Count(out, "recved=") >= connections }
}
