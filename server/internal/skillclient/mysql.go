package skillclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"

	"picus/internal/skilltool"
)

type mysqlDriver struct{}

func init() { Register(mysqlDriver{}) }

func (mysqlDriver) Protocol() string { return skilltool.ProtocolMySQL }

func (mysqlDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	component := t.Component
	if component == "" {
		component = skilltool.ProtocolMySQL
	}
	if err := checkCall(component, call); err != nil {
		return err
	}
	request := call.Request.SQL
	conn, err := connectMySQL(ctx, t)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The allowlist is the main read-only boundary, with a read-only account as the final barrier.
	// Session settings add defense where the server supports them.
	ms := remaining(ctx, t.Timeout).Milliseconds()
	switch t.Component {
	case skilltool.ComponentMySQL:
		if err := mysqlExec(conn, "SET SESSION TRANSACTION READ ONLY"); err != nil {
			return mysqlFailure(ctx, t, err, KindServer)
		}
		_ = mysqlExec(conn, fmt.Sprintf("SET SESSION MAX_EXECUTION_TIME = %d", ms))
	case "tidb":
		_ = mysqlExec(conn, fmt.Sprintf("SET SESSION max_execution_time = %d", ms))
	case "starrocks", "doris":
		_ = mysqlExec(conn, fmt.Sprintf("SET query_timeout = %d", max(1, (ms+999)/1000)))
	}

	writer := rowWriter{out: out, style: StyleTable, limit: call.rowLimit(), maskSQL: true}
	switch request.Format {
	case "vertical":
		writer.style = StyleVertical
	case "batch":
		writer.style = StyleBatch
	case "batch-noheader":
		writer.style = StyleBatchNoHeader
	}
	result := new(mysql.Result)
	defer result.Close()
	var selected []int
	variableColumn := -1
	err = conn.ExecuteSelectStreaming(request.Statement, result, func(values []mysql.FieldValue) error {
		if variableColumn >= 0 && skilltool.ExcludedGaleraVariable(string(values[variableColumn].AsString())) {
			return nil
		}
		row := make([]string, len(selected))
		for i, index := range selected {
			value := values[index]
			if value.Type == mysql.FieldValueTypeString {
				row[i] = string(value.AsString())
			} else {
				row[i] = value.String()
			}
		}
		return writer.add(row)
	}, func(result *mysql.Result) error {
		columns := make([]string, len(result.Fields))
		for i, field := range result.Fields {
			columns[i] = string(field.Name)
			if t.Component == skilltool.ComponentMySQL && strings.EqualFold(columns[i], "variable_name") {
				variableColumn = i
			}
		}
		writer.cols, selected = mysqlOutputColumns(columns, request.Columns)
		if request.Columns != "" && len(selected) == 0 {
			return Errorf(KindProtocol, "SHOW response has none of the configured columns")
		}
		return nil
	})
	if errors.Is(err, ErrOutputFull) {
		return nil
	}
	if err != nil {
		return mysqlFailure(ctx, t, err, KindProtocol)
	}
	return outputError(t, ctx, writer.done())
}

func mysqlOutputColumns(columns []string, allow string) (names []string, indexes []int) {
	if allow == "" {
		indexes = make([]int, len(columns))
		for i := range columns {
			indexes[i] = i
		}
		return columns, indexes
	}
	for name := range strings.SplitSeq(allow, ",") {
		for i, column := range columns {
			if strings.EqualFold(column, name) {
				names, indexes = append(names, column), append(indexes, i)
				break
			}
		}
	}
	return names, indexes
}

func (mysqlDriver) Probe(ctx context.Context, t *Target) (string, error) {
	conn, err := connectMySQL(ctx, t)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	result, err := conn.Execute("SELECT 1")
	if err != nil {
		return "", mysqlFailure(ctx, t, err, KindServer)
	}
	defer result.Close()
	value, err := result.GetInt(0, 0)
	if err != nil || value != 1 {
		return "", Errorf(KindProtocol, "unexpected SELECT 1 response")
	}
	version, _ := mysqlVersion(ctx, t, conn)
	label := map[string]string{"mysql": "MySQL", "tidb": "TiDB", "starrocks": "StarRocks", "doris": "Doris", "proxysql": "ProxySQL"}[t.Component]
	return probeSummary(t, "SELECT 1 返回 1", label, version), nil
}

func (mysqlDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	conn, err := connectMySQL(ctx, t)
	if err != nil {
		return Detected{}, err
	}
	defer conn.Close()
	return mysqlVersion(ctx, t, conn)
}

func mysqlVersion(ctx context.Context, t *Target, conn *client.Conn) (Detected, error) {
	statement := "SELECT VERSION()"
	switch t.Component {
	case "mysql":
		statement = "SELECT VERSION(), @@version_comment"
	case "starrocks":
		statement = "SELECT current_version()"
	case "doris":
		statement = "SELECT @@version_comment"
	case "proxysql":
		statement = "SELECT @@version"
	}
	var found Detected
	// The fixed version SELECTs read server metadata without using session or model values.
	result, err := conn.Execute(statement)
	if err != nil && t.Component == "mysql" {
		result, err = conn.Execute("SELECT VERSION()")
	}
	if err != nil {
		if t.Component == "mysql" {
			found.Traits = mysqlTraits(conn, "", "")
			return found, nil
		}
		return found, mysqlFailure(ctx, t, err, KindServer)
	}
	defer result.Close()
	version, err := result.GetString(0, 0)
	if err != nil {
		return found, mysqlFailure(ctx, t, err, KindProtocol)
	}
	found.Raw = strings.TrimSpace(strings.TrimRight(version, "\x00"))
	switch t.Component {
	case "mysql":
		comment, _ := result.GetString(0, 1)
		found.Traits = mysqlTraits(conn, found.Raw, comment)
	case "starrocks", "doris":
		mode := mysqlOLAPMode(conn, t.Component)
		if mode == "" && t.Component == "doris" {
			if v, ok := skilltool.DetectedVersion(t.Component, found.Raw, nil); ok && v.Matches("<3.0") {
				mode = "shared-nothing"
			}
		}
		if mode != "" {
			found.Traits = map[string]string{"mode": mode}
		}
	}
	return found, nil
}

// The statements below are fixed, read-only metadata probes. The connection is bound to
// the probe context and deadline by Dialer. No catalog or model input becomes SQL here.
func mysqlTraits(conn *client.Conn, version, comment string) map[string]string {
	traits := make(map[string]string)
	banner := strings.ToLower(version + " " + comment)
	switch {
	case strings.Contains(banner, "mariadb"):
		traits["flavor"] = "mariadb"
	case strings.Contains(banner, "percona"), strings.Contains(banner, "xtradb cluster"):
		traits["flavor"] = "percona"
	case version != "" && comment != "":
		traits["flavor"] = "mysql"
	}
	if strings.Contains(banner, "xtradb cluster") {
		traits["cluster"] = "galera"
		return traits
	}
	wsrepOn, readOn := mysqlTraitValue(conn, "SHOW GLOBAL VARIABLES LIKE 'wsrep_on'", 1)
	wsrepSize, readSize := mysqlTraitValue(conn, "SHOW GLOBAL STATUS LIKE 'wsrep_cluster_size'", 1)
	size, sizeErr := strconv.Atoi(wsrepSize)
	if strings.EqualFold(wsrepOn, "on") || wsrepOn == "1" || size > 0 {
		traits["cluster"] = "galera"
		return traits
	}
	if !readOn || !readSize || wsrepSize != "" && (sizeErr != nil || size < 0) {
		return traits
	}
	if traits["flavor"] == "mariadb" {
		traits["cluster"] = "none"
		return traits
	}
	members, readMembers := mysqlTraitValue(conn, "SELECT 1 FROM performance_schema.replication_group_members WHERE member_id <> '' LIMIT 1", 0)
	if members == "1" {
		traits["cluster"] = "group-replication"
	} else if readMembers {
		if enabled, _ := mysqlTraitValue(conn, "SELECT @@performance_schema", 0); enabled == "1" || strings.EqualFold(enabled, "on") {
			traits["cluster"] = "none"
		}
	}
	return traits
}

// StarRocks run_mode and Doris deploy_mode describe the configured storage architecture.
// For older or restricted servers, topology is a fallback only when it provides evidence.
func mysqlOLAPMode(conn *client.Conn, component string) string {
	if component == "starrocks" {
		mode, _ := mysqlTraitValue(conn, "ADMIN SHOW FRONTEND CONFIG LIKE 'run_mode'", 1)
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "shared_data", "shared-data":
			return "shared-data"
		case "shared_nothing", "shared-nothing":
			return "shared-nothing"
		}
		if backend, ok := mysqlTraitValue(conn, "SHOW BACKENDS", 0); ok {
			if backend != "" {
				return "shared-nothing"
			}
			if compute, _ := mysqlTraitValue(conn, "SHOW COMPUTE NODES", 0); compute != "" {
				return "shared-data"
			}
		}
		return ""
	}
	mode, haveMode := mysqlTraitValue(conn, "ADMIN SHOW FRONTEND CONFIG LIKE 'deploy_mode'", 1)
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "cloud":
		return "shared-data"
	case "", "local":
		// Doris 3.x uses an empty deploy_mode in local mode and also recognizes
		// the legacy cloud_unique_id setting. Probe both before treating empty as local.
		if haveMode {
			id, ok := mysqlTraitValue(conn, "ADMIN SHOW FRONTEND CONFIG LIKE 'cloud_unique_id'", 1)
			if ok {
				if id != "" {
					return "shared-data"
				}
				return "shared-nothing"
			}
		}
	}
	if group, _ := mysqlTraitValue(conn, "SHOW COMPUTE GROUPS", 0); group != "" {
		return "shared-data"
	}
	if group, _ := mysqlTraitValue(conn, "SHOW COMPUTE CLUSTERS", 0); group != "" {
		return "shared-data"
	}
	return ""
}

// mysqlTraitValue distinguishes a successful empty query from a failed probe.
func mysqlTraitValue(conn *client.Conn, statement string, column int) (string, bool) {
	result, err := conn.Execute(statement)
	if err != nil {
		return "", false
	}
	defer result.Close()
	if result.RowNumber() == 0 {
		return "", true
	}
	value, err := result.GetString(0, column)
	return value, err == nil
}

func mysqlExec(conn *client.Conn, statement string) error {
	result, err := conn.Execute(statement)
	if result != nil {
		result.Close()
	}
	return err
}

func connectMySQL(ctx context.Context, t *Target) (*client.Conn, error) {
	settings, err := mysqlDefaults(t)
	if err != nil {
		return nil, err
	}
	defaultMode := "disable"
	if t.Component == skilltool.ComponentMySQL {
		defaultMode = "verify"
	}
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	tlsTarget := Target{TLS: settings.mode, CA: settings.ca}
	cfg, _, err := TLSConfig(&tlsTarget, host, defaultMode)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		if settings.identity && cfg.RootCAs != nil {
			cfg.InsecureSkipVerify = false
			cfg.VerifyPeerCertificate = nil
		}
		if settings.cert != nil {
			cfg.Certificates = []tls.Certificate{*settings.cert}
		}
	}

	timeout := remaining(ctx, t.Timeout)
	// The library leaves CLIENT_LOCAL_FILES and CLIENT_MULTI_STATEMENTS off by default.
	// Its streaming and ordinary result readers reject LOCAL INFILE with ErrMalformPacket.
	// This is required even for approved SQL because a malicious server can request a local file.
	conn, err := client.ConnectWithDialer(ctx, "tcp", address, settings.user, settings.password, settings.database,
		t.Dialer.DialContext, func(conn *client.Conn) error {
			conn.SetTLSConfig(cfg)
			conn.SetAttributes(map[string]string{"_client_name": "picus-edge"})
			conn.ReadTimeout, conn.WriteTimeout = timeout, timeout
			// Use an utf8mb4 collation understood by older MySQL-family handshakes too.
			return conn.SetCollation("utf8mb4_general_ci")
		})
	if err != nil {
		return nil, mysqlFailure(ctx, t, err, KindConnect)
	}
	// ProxySQL admin uses its native handshake settings and the read-only stats account.
	if t.Component != "proxysql" {
		if err := conn.SetCharset("utf8mb4"); err != nil {
			conn.Close()
			return nil, mysqlFailure(ctx, t, err, KindServer)
		}
	}
	return conn, nil
}

func mysqlFailure(ctx context.Context, t *Target, err error, fallback Kind) error {
	var server *mysql.MyError
	if errors.As(err, &server) {
		kind := KindServer
		switch server.Code {
		case 1044, 1045, 1698:
			kind = KindAuth
		case 2026:
			kind = KindTLS
		}
		return &Error{Kind: kind, Msg: t.Redact(server.Error())}
	}
	if errors.Is(err, mysql.ErrMalformPacket) {
		fallback = KindProtocol
	}
	return t.failure(ctx, err, fallback)
}
