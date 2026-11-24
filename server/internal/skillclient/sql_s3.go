package skillclient

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	goora "github.com/sijms/go-ora/v2"

	"picus/internal/skilltool"
)

type s3SQLDriver struct{ protocol string }

func init() {
	Register(s3SQLDriver{skilltool.ProtocolSQLServer})
	Register(s3SQLDriver{skilltool.ProtocolOracle})
}

func (d s3SQLDriver) Protocol() string { return d.protocol }

// s3Dialer 将协议库的拨号和读预算绑定到整个技能调用。
type s3Dialer struct {
	ctx   context.Context
	guard *Dialer
}

func (d s3Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.guard.dialContext(d.ctx, ctx, network, address)
}

func (d s3Dialer) Dial(network, address string) (net.Conn, error) {
	return d.DialContext(d.ctx, network, address)
}

func (d s3SQLDriver) open(ctx context.Context, t *Target) (*sql.DB, error) {
	if len(t.Endpoints) != 1 || t.Dialer == nil {
		return nil, Errorf(KindNotRegistered, "需要一个单独登记的数据库端点")
	}
	address := t.Endpoints[0]
	host, port, err := net.SplitHostPort(address)
	if err != nil || t.Username == "" {
		return nil, Errorf(KindConfig, "需要登记数据库地址和登录账号")
	}
	t.AddSecret(t.Password)
	guard := s3Dialer{ctx, t.Dialer}
	if d.protocol == skilltool.ProtocolSQLServer {
		q := url.Values{"database": {t.Database}, "app name": {"picus-edge"}}
		if t.Database == "" {
			q.Set("database", "master")
		}
		cfg, secure, err := TLSConfig(t, host, "verify")
		if err != nil {
			return nil, err
		}
		if secure {
			q.Set("encrypt", "true")
		} else {
			q.Set("encrypt", "disable")
		}
		u := url.URL{Scheme: "sqlserver", Host: address, User: url.UserPassword(t.Username, t.Password), RawQuery: q.Encode()}
		t.AddSecret(u.User.String())
		c, err := msdsn.Parse(u.String())
		if err != nil {
			return nil, t.failure(ctx, err, KindConfig)
		}
		if secure {
			c.TLSConfig = cfg
		}
		connector := mssql.NewConnectorConfig(c)
		connector.Dialer = guard
		return sql.OpenDB(connector), nil
	}
	if !skilltool.ValidOracleServiceName(t.Database) {
		return nil, Errorf(KindConfig, "Oracle 连接需登记 database 为服务名")
	}
	if len(t.CA) != 0 {
		return nil, Errorf(KindConfig, "Oracle TCPS 证书使用系统信任库")
	}
	q := url.Values{}
	switch t.TLS {
	case "", "disable":
	case "verify", "skip-verify":
		q.Set("SSL", "enable")
		q.Set("SSL VERIFY", "true")
		if t.TLS == "skip-verify" {
			q.Set("SSL VERIFY", "false")
		}
	default:
		return nil, Errorf(KindConfig, "Oracle TLS 模式无效")
	}
	u := url.URL{Scheme: "oracle", Host: net.JoinHostPort(host, port), Path: "/" + t.Database,
		User: url.UserPassword(t.Username, t.Password), RawQuery: q.Encode()}
	t.AddSecret(u.User.String())
	connector := oracleGuardedConnector(goora.NewConnector(u.String()), guard)
	if connector == nil {
		return nil, Errorf(KindConfig, "Oracle 连接器无法安装地址守卫")
	}
	return sql.OpenDB(connector), nil
}

// go-ora 的拨号接口是库自己的具名类型。安装失败时禁止建立连接。
func oracleGuardedConnector(connector driver.Connector, dialer s3Dialer) driver.Connector {
	value := reflect.ValueOf(connector)
	argument := reflect.ValueOf(dialer)
	for _, name := range []string{"WithDialer", "SetDialer", "Dialer"} {
		method := value.MethodByName(name)
		if method.IsValid() && method.Type().NumIn() == 1 && argument.Type().AssignableTo(method.Type().In(0)) {
			results := method.Call([]reflect.Value{argument})
			if len(results) == 1 {
				if configured, ok := results[0].Interface().(driver.Connector); ok {
					return configured
				}
			}
			return connector
		}
	}
	return nil
}

func (d s3SQLDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(d.protocol, call.Request); v != nil {
		return v
	}
	statement, v := skilltool.S3SQLStatement(d.protocol, call.Request.SQL)
	if v != nil {
		return v
	}
	if edition := call.Traits["engine_edition"]; d.protocol == skilltool.ProtocolSQLServer &&
		edition != "" && edition != "2" && edition != "3" && edition != "4" {
		return Errorf(KindNoVariant, "SQL Server 当前引擎版本类型不在目录覆盖范围（EngineEdition=%s）", edition)
	}
	ctx, cancel := s3Timeout(ctx, t, 10*time.Second)
	defer cancel()
	db, err := d.open(ctx, t)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return s3SQLError(ctx, t, err, KindConnect)
	}
	defer conn.Close()
	if d.protocol == skilltool.ProtocolSQLServer {
		// 固定会话设置，确保 XML 诊断可用并限制等待锁的时间。
		if _, err = conn.ExecContext(ctx, "SET QUOTED_IDENTIFIER ON; SET LOCK_TIMEOUT 3000; SET NOCOUNT ON"); err != nil {
			return s3SQLError(ctx, t, err, KindServer)
		}
	}
	rows, err := conn.QueryContext(ctx, statement)
	if err != nil {
		return s3SQLError(ctx, t, err, KindServer)
	}
	defer rows.Close()
	return outputError(t, ctx, writeS3SQLRows(s3BoundedOutput(out), t, rows, call.rowLimit()))
}

func (d s3SQLDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	ctx, cancel := s3Timeout(ctx, t, 5*time.Second)
	defer cancel()
	db, err := d.open(ctx, t)
	if err != nil {
		return Detected{}, err
	}
	defer db.Close()
	result := Detected{Traits: make(map[string]string)}
	if d.protocol == skilltool.ProtocolOracle {
		var container sql.NullString
		err = db.QueryRowContext(ctx, skilltool.OracleVersionSQL).Scan(&result.Raw, &container)
		if err == nil {
			result.Traits["container"] = "pdb"
			if !container.Valid || container.String == "" || container.String == "CDB$ROOT" {
				result.Traits["container"] = "root"
			}
		}
	} else {
		var hadr, edition sql.NullString
		err = db.QueryRowContext(ctx, skilltool.SQLServerVersionSQL).Scan(&result.Raw, &hadr, &edition)
		if err == nil {
			result.Traits["hadr"], result.Traits["engine_edition"] = hadr.String, edition.String
			var sessions int
			if db.QueryRowContext(ctx, skilltool.SQLServerAgentSQL).Scan(&sessions) == nil && sessions > 0 {
				result.Traits["agent"] = "yes"
			}
		}
	}
	if err != nil {
		return Detected{}, s3SQLError(ctx, t, err, KindServer)
	}
	t.responseVersion = result.Raw
	return result, nil
}

func (d s3SQLDriver) Probe(ctx context.Context, t *Target) (string, error) {
	detected, err := d.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "连接成功", d.protocol, detected), nil
}

func s3SQLError(ctx context.Context, t *Target, err error, fallback Kind) error {
	var server mssql.Error
	if errors.As(err, &server) {
		switch server.Number {
		case 18452, 18456, 300, 297, 229, 916:
			fallback = KindAuth
		}
		err = fmt.Errorf("SQL Server %d: %s", server.Number, server.Message)
	}
	message := err.Error()
	if strings.Contains(message, "18456") || strings.Contains(message, "ORA-01017") ||
		strings.Contains(message, "ORA-28000") || strings.Contains(strings.ToLower(message), "login failed") {
		fallback = KindAuth
	}
	return s3Failure(ctx, t, err, fallback)
}

var oracleCode = regexp.MustCompile("ORA-[0-9]{3,5}")

// 自由文本只交付结构化错误号或遮蔽标记，避免截断的 SQL 和日志漏出业务值。
func s3SQLCell(t *Target, column, value string) string {
	if value == "" || value == "NULL" {
		return value
	}
	switch strings.ToLower(column) {
	case "statement_text", "message", "last_connect_error_description":
		return "***"
	case "message_text", "error":
		if codes := oracleCode.FindAllString(value, 4); len(codes) > 0 {
			return strings.Join(codes, " ")
		}
		return "***"
	}
	return s3Short(s3Redact(t, MaskConfigValue(column, value)), 200)
}

func writeS3SQLRows(out io.Writer, t *Target, rows *sql.Rows, limit int) error {
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range dest {
		dest[i] = &values[i]
	}
	writer := rowWriter{out: out, cols: columns, style: StyleBatch, limit: limit}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		row := make([]string, len(columns))
		for i, value := range values {
			switch v := value.(type) {
			case nil:
				row[i] = "NULL"
			case []byte:
				if strings.EqualFold(columns[i], "query_hash") {
					row[i] = hex.EncodeToString(v)
				} else {
					row[i] = string(v)
				}
			case time.Time:
				row[i] = v.Format(time.RFC3339Nano)
			default:
				row[i] = fmt.Sprint(v)
			}
			row[i] = s3SQLCell(t, columns[i], row[i])
		}
		if len(columns) >= 2 && strings.EqualFold(columns[0], "name") && strings.EqualFold(columns[1], "value") &&
			strings.HasPrefix(strings.ToLower(row[0]), "log_archive_dest_") {
			row[1] = "***"
		}
		if err := writer.add(row); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return s3SQLError(context.Background(), t, err, KindServer)
	}
	return writer.done()
}

func s3Short(s string, size int) string {
	if len(s) <= size {
		return s
	}
	for !utf8.RuneStart(s[size]) {
		size--
	}
	return s[:size]
}
