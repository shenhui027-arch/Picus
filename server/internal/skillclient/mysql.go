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

func (mysqlDriver) Run(ctx context.Context, t *Target, op Op, out io.Writer) error {
	if (op.Program != "mysql" && op.Program != "mariadb") || skilltool.CheckArgv(t.Component, op.Program, op.Args) != nil {
		return Errorf(KindConfig, "MySQL command is not allowed")
	}
	var statement, database string
	vertical, table, noHeader := false, false, false
	for i := 0; i < len(op.Args); i++ {
		option, value, inline := strings.Cut(op.Args[i], "=")
		switch option {
		case "-E", "--vertical":
			vertical = true
		case "-t", "--table":
			table = true
		case "-N", "--skip-column-names":
			noHeader = true
		case "-e", "--execute", "-D", "--database":
			if !inline {
				i++
				value = op.Args[i]
			}
			if option == "-e" || option == "--execute" {
				statement = value
			} else {
				database = value
			}
		}
	}

	conn, err := connectMySQL(ctx, t, database)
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

	writer := rowWriter{out: out, style: StyleBatch}
	switch {
	case vertical:
		writer.style = StyleVertical
	case table:
		writer.style = StyleTable
	case noHeader:
		writer.style = StyleBatchNoHeader
	}
	result := new(mysql.Result)
	defer result.Close()
	err = conn.ExecuteSelectStreaming(statement, result, func(values []mysql.FieldValue) error {
		row := make([]string, len(values))
		for i := range values {
			if values[i].Type == mysql.FieldValueTypeString {
				row[i] = string(values[i].AsString())
			} else {
				row[i] = values[i].String()
			}
		}
		return writer.add(row)
	}, func(result *mysql.Result) error {
		for _, field := range result.Fields {
			writer.cols = append(writer.cols, string(field.Name))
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

func (mysqlDriver) Probe(ctx context.Context, t *Target) (string, error) {
	conn, err := connectMySQL(ctx, t, "")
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
	return t.Sanitize(fmt.Sprintf("SELECT 1 返回 1（服务端 %s）", strings.TrimRight(conn.GetServerVersion(), "\x00"))), nil
}

func mysqlExec(conn *client.Conn, statement string) error {
	result, err := conn.Execute(statement)
	if result != nil {
		result.Close()
	}
	return err
}

func connectMySQL(ctx context.Context, t *Target, database string) (*client.Conn, error) {
	settings, err := mysqlDefaults(t)
	if err != nil {
		return nil, err
	}
	if database != "" {
		settings.database = database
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
		return &Error{Kind: kind, Msg: t.Sanitize(server.Error())}
	}
	if errors.Is(err, mysql.ErrMalformPacket) {
		fallback = KindProtocol
	}
	return t.failure(ctx, err, fallback)
}

