package skillclient

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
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

func (postgresDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	component := t.Component
	if component == "" {
		component = skilltool.ProtocolPostgres
	}
	if err := checkCall(component, call); err != nil {
		return err
	}
	request := call.Request.SQL
	conn, err := connectPostgres(ctx, t, request.Database)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if strings.Contains(strings.ToLower(request.Statement), "pg_stat_statements") {
		sources, refusal := skilltool.PostgresExtensionSources(request.Statement)
		if refusal != nil {
			return refusal
		}
		for _, source := range sources {
			var belongs bool
			err := conn.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_catalog.pg_extension e
				JOIN pg_catalog.pg_depend d ON d.refobjid = e.oid
				JOIN pg_catalog.pg_class c ON c.oid = d.objid AND c.relnamespace = e.extnamespace
				JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
				WHERE e.extname = 'pg_stat_statements' AND d.deptype = 'e'
				  AND d.refclassid = 'pg_catalog.pg_extension'::regclass
				  AND d.classid = 'pg_catalog.pg_class'::regclass
				  AND d.objsubid = 0 AND c.relkind = 'v'
				  AND n.nspname || '.' || c.relname = $1
			)`, source).Scan(&belongs)
			if err != nil {
				return postgresFailure(ctx, t, err, KindServer)
			}
			if !belongs {
				return Errorf(KindConfig, "PostgreSQL source is not a view owned by pg_stat_statements")
			}
		}
	}
	rows, err := postgresQuery(ctx, conn, request.Statement)
	if err != nil {
		return postgresFailure(ctx, t, err, KindServer)
	}
	defer rows.Close()
	// Statistics query text may be returned under a SQL alias.
	writer := rowWriter{out: out, style: StyleAligned, limit: call.rowLimit(), maskSQL: true,
		shortenSQL: strings.Contains(strings.ToLower(request.Statement), "pg_stat_statements")}
	switch request.Format {
	case "expanded":
		writer.style = StyleExpanded
	case "unaligned":
		writer.style = StyleUnaligned
	case "tuples":
		writer.style = StyleUnalignedTuples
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
	return probeSummary(t, "SELECT 1 返回 1", "PostgreSQL", postgresVersion(ctx, conn)), nil
}

func (postgresDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	conn, err := connectPostgres(ctx, t, "")
	if err != nil {
		return Detected{}, err
	}
	defer conn.Close(ctx)
	return postgresVersion(ctx, conn), nil
}

func postgresVersion(ctx context.Context, conn *pgx.Conn) Detected {
	version := Detected{Raw: conn.PgConn().ParameterStatus("server_version")}
	// Fixed pg_catalog function, read-only and limited by the connection's context and statement timeout.
	var recovery bool
	if err := conn.QueryRow(ctx, "SELECT pg_catalog.pg_is_in_recovery()").Scan(&recovery); err == nil {
		role := "primary"
		if recovery {
			role = "standby"
		}
		version.Traits = map[string]string{"role": role}
	}
	return version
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
		"search_path":                   "pg_catalog",
		"statement_timeout":             strconv.FormatInt(remaining(ctx, t.Timeout).Milliseconds(), 10),
		"application_name":              "picus-edge",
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
		return &Error{Kind: kind, Msg: t.Redact(server.Error())}
	}
	var oversized *pgproto3.ExceededMaxBodyLenErr
	if errors.As(err, &oversized) {
		fallback = KindProtocol
	}
	return t.failure(ctx, err, fallback)
}
