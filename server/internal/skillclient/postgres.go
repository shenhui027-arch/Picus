package skillclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"

	"picus/internal/skilltool"
)

type postgresDriver struct{}

func init() { Register(postgresDriver{}) }

func (postgresDriver) Protocol() string { return skilltool.ProtocolPostgres }

func (postgresDriver) Run(ctx context.Context, t *Target, op Op, out io.Writer) error {
	if op.Program != "psql" || skilltool.CheckArgv(t.Component, op.Program, op.Args) != nil {
		return Errorf(KindConfig, "PostgreSQL command is not allowed")
	}
	var database, statement string
	expanded, unaligned, tuples := false, false, false
	for i := 0; i < len(op.Args); i++ {
		switch op.Args[i] {
		case "-A":
			unaligned = true
		case "-x":
			expanded = true
		case "-t":
			tuples = true
		case "-c":
			i++
			statement = op.Args[i]
		case "-d":
			i++
			database = op.Args[i]
		}
	}
	conn, err := connectPostgres(ctx, t, database)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	rows, err := postgresQuery(ctx, conn, statement)
	if err != nil {
		return postgresFailure(ctx, t, err, KindServer)
	}
	defer rows.Close()
	writer := rowWriter{out: out, style: StyleAligned}
	switch {
	case expanded:
		writer.style = StyleExpanded
	case unaligned && tuples:
		writer.style = StyleUnalignedTuples
	case unaligned:
		writer.style = StyleUnaligned
	case tuples:
		writer.style = styleAlignedTuples
	}
	for rows.Next() {
		if writer.cols == nil {
			for _, field := range rows.FieldDescriptions() {
				writer.cols = append(writer.cols, field.Name)
			}
		}
		raw := rows.RawValues()
		row := make([]string, len(raw))
		for i, value := range raw {
			row[i] = string(value) // psql displays NULL as empty by default.
		}
		if err := writer.add(row); err != nil {
			// pgx.Rows.Close drains the result. Close the socket first when output is full.
			_ = conn.PgConn().Conn().Close()
			return outputError(t, ctx, err)
		}
	}
	if err := rows.Err(); err != nil {
		return postgresFailure(ctx, t, err, KindProtocol)
	}
	return outputError(t, ctx, writer.done())
}

func (postgresDriver) Probe(ctx context.Context, t *Target) (string, error) {
	conn, err := connectPostgres(ctx, t, "")
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	rows, err := postgresQuery(ctx, conn, "SELECT 1")
	if err != nil {
		return "", postgresFailure(ctx, t, err, KindServer)
	}
	defer rows.Close()
	ok := rows.Next() && len(rows.RawValues()) == 1 && string(rows.RawValues()[0]) == "1"
	rows.Close()
	if rows.Err() != nil {
		return "", postgresFailure(ctx, t, rows.Err(), KindProtocol)
	}
	if !ok {
		return "", Errorf(KindProtocol, "unexpected SELECT 1 response")
	}
	return t.Sanitize(fmt.Sprintf("SELECT 1 返回 1（服务端 %s）", conn.PgConn().ParameterStatus("server_version"))), nil
}

func postgresQuery(ctx context.Context, conn *pgx.Conn, statement string) (pgx.Rows, error) {
	return conn.Query(ctx, statement, pgx.QueryExecModeDescribeExec, pgx.QueryResultFormats{pgtype.TextFormatCode})
}

func connectPostgres(ctx context.Context, t *Target, database string) (*pgx.Conn, error) {
	if t.ClientConfig != nil {
		return nil, Errorf(KindConfig, "postgres does not take client_config")
	}
	if database == "" {
		database = t.Database
		if database == "" {
			database = "postgres"
		}
	}
	host, port, err := net.SplitHostPort(t.Endpoints[0])
	if err != nil {
		return nil, Errorf(KindConfig, "invalid PostgreSQL endpoint")
	}
	portNum, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, Errorf(KindConfig, "invalid PostgreSQL port")
	}
	prefer := t.TLS == "" && len(t.CA) == 0
	cfg, _, err := TLSConfig(t, host, "skip-verify")
	if err != nil {
		return nil, err
	}

	// pgx requires a parsed config and opens passfile even with a nonempty password.
	// Pin that path to the null device. PGSERVICE cannot be cleared by a DSN override.
	if os.Getenv("PGSERVICE") != "" {
		return nil, Errorf(KindConfig, "PGSERVICE must be unset for the native PostgreSQL client")
	}
	config, err := pgx.ParseConfig("host=placeholder port=5432 user=placeholder password=placeholder dbname=placeholder " +
		"sslmode=disable sslrootcert='' sslnegotiation=postgres target_session_attrs=any connect_timeout=5 " +
		"passfile='" + os.DevNull + "' servicefile='" + os.DevNull + "'")
	if err != nil {
		return nil, Errorf(KindConfig, "cannot initialize native PostgreSQL configuration")
	}
	config.Host, config.Port = host, uint16(portNum)
	config.User, config.Password, config.Database = t.Username, t.Password, database
	config.TLSConfig, config.Fallbacks = cfg, nil
	if prefer {
		config.Fallbacks = []*pgconn.FallbackConfig{{Host: host, Port: uint16(portNum)}}
	}
	config.ConnectTimeout = 5 * time.Second
	buildFrontend := config.BuildFrontend
	config.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
		frontend := buildFrontend(r, w)
		frontend.SetMaxBodyLen(int(t.Dialer.budget))
		return frontend
	}
	config.DialFunc = func(dctx context.Context, network, address string) (net.Conn, error) {
		return t.Dialer.dialContext(ctx, dctx, network, address)
	}
	config.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		return []string{host}, nil
	}
	config.RuntimeParams = map[string]string{
		"default_transaction_read_only": "on",
		"search_path": "pg_catalog",
		"statement_timeout": strconv.FormatInt(remaining(ctx, t.Timeout).Milliseconds(), 10),
		"application_name": "picus-edge",
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, postgresFailure(ctx, t, err, KindConnect)
	}
	return conn, nil
}

func postgresFailure(ctx context.Context, t *Target, err error, fallback Kind) error {
	var server *pgconn.PgError
	if errors.As(err, &server) {
		kind := KindServer
		if server.Code == "28P01" || server.Code == "28000" {
			kind = KindAuth
		}
		return &Error{Kind: kind, Msg: t.Sanitize(fmt.Sprintf("ERROR: %s (SQLSTATE %s)", server.Message, server.Code))}
	}
	var oversized *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &oversized) {
		fallback = KindProtocol
	}
	return t.failure(ctx, err, fallback)
}

