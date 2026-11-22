package skillclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/go-mysql-org/go-mysql/client"
	"github.com/go-mysql-org/go-mysql/mysql"

	"picus/internal/skilltool"
)

type mysqlDriver struct{}

func init() { Register(mysqlDriver{}) }

func (mysqlDriver) Protocol() string { return skilltool.ProtocolMySQL }

func (mysqlDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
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
	err = conn.ExecuteSelectStreaming(request.Statement, result, func(values []mysql.FieldValue) error {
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
	label := map[string]string{"mysql": "MySQL", "tidb": "TiDB", "starrocks": "StarRocks", "doris": "Doris"}[t.Component]
	return probeSummary(t, "SELECT 1 返回 1", label, version), nil
}

func (mysqlDriver) Version(ctx context.Context, t *Target) (string, error) {
	conn, err := connectMySQL(ctx, t)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return mysqlVersion(ctx, t, conn)
}

func mysqlVersion(ctx context.Context, t *Target, conn *client.Conn) (string, error) {
	statement := "SELECT VERSION()"
	switch t.Component {
	case "starrocks":
		statement = "SELECT current_version()"
	case "doris":
		statement = "SELECT @@version_comment"
	}
	result, err := conn.Execute(statement)
	if err != nil {
		return "", mysqlFailure(ctx, t, err, KindServer)
	}
	defer result.Close()
	version, err := result.GetString(0, 0)
	if err != nil {
		return "", mysqlFailure(ctx, t, err, KindProtocol)
	}
	return strings.TrimSpace(strings.TrimRight(version, "\x00")), nil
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
	if err := conn.SetCharset("utf8mb4"); err != nil {
		conn.Close()
		return nil, mysqlFailure(ctx, t, err, KindServer)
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

