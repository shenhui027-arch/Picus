package skillclient

import (
	"strings"
	"testing"
	"unicode/utf8"
)

type markedOutput struct {
	strings.Builder
	truncated bool
}

func (w *markedOutput) MarkTruncated() { w.truncated = true }

func TestMaskConfigValue(t *testing.T) {
	for _, name := range []string{
		"requirepass", "masterauth", "master_auth", "SSL_Key_Password", "sasl.jaas.config",
		"listener.name.internal.scram.sasl.jaas.config", "api_key", "secret_key", "tls-key-file-pass",
		"ldap_bind_passwd", "ssl_key", "db.pwd", "tls-passphrase", "service_credentials", "PRIVATE-Key-Path",
	} {
		if got := MaskConfigValue(name, "/path/or/value"); got != "***" {
			t.Errorf("%s = %q, want masked (including ssl_key paths)", name, got)
		}
	}
	for _, name := range []string{
		"key_buffer_size", "keyspace", "keyspace_hits", "tcp-keepalive", "masteruser",
		"default_authentication_plugin", "auth_socket_plugin",
	} {
		if got := MaskConfigValue(name, "value"); got != "value" {
			t.Errorf("%s = %q, want original value", name, got)
		}
	}
}

func TestMaskConnectionStrings(t *testing.T) {
	text := "postgresql://reader:p%40ss:again@db:5442/db?password=second&sslmode=require " +
		"PWD=one;other=123 password = 'with a space' next Password=\"quoted\" dsn=redis://host:6379 PasswordCount=5"
	want := "postgresql://reader:***@db:5442/db?password=***&sslmode=require " +
		"PWD=***;other=123 password = *** next Password=*** dsn=redis://host:6379 PasswordCount=5"
	if got := MaskConnectionStrings(text); got != want || MaskConnectionStrings(got) != got {
		t.Fatalf("connection string mask: %q", got)
	}
}

func TestSQLConfigRowsAreMaskedBeforeFormatting(t *testing.T) {
	for _, tc := range []struct {
		name         string
		columns, row []string
		want         string
	}{
		{"MySQL SHOW VARIABLES (paths too)", []string{"Variable_name", "Value"}, []string{"ssl_key", "/server/key.pem"}, "ssl_key\t***\n"},
		{"MySQL global variables", []string{"variable_name", "variable_value"}, []string{"key_buffer_size", "8192"}, "key_buffer_size\t8192\n"},
		{"PostgreSQL pg_settings", []string{"name", "setting", "source"}, []string{"some.password", "test-value", "file"}, "some.password\t***\tfile\n"},
		{"PostgreSQL SHOW ALL", []string{"name", "setting", "description"}, []string{"primary_conninfo", "host=db password=private", "source DSN"}, "primary_conninfo\thost=db password=***\tsource DSN\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			w := rowWriter{out: &out, cols: tc.columns, style: StyleBatchNoHeader, maskSQL: true}
			if err := w.add(tc.row); err != nil || out.String() != tc.want {
				t.Fatalf("row = %q, err=%v, want %q", out.String(), err, tc.want)
			}
		})
	}
}

func TestSQLQueryTextLimit(t *testing.T) {
	query := "SELECT 'postgres://reader:masked@db' " + strings.Repeat("字", 240)
	for _, tc := range []struct {
		column     string
		shortenAll bool
	}{
		{"query", false},
		{"SQL", false},
		{"sql_text", false},
		{"statement", false},
		{"digest_text", false},
		{"renamed", true},
	} {
		row := []string{query}
		maskSQLRow([]string{tc.column}, row, tc.shortenAll)
		if utf8.RuneCountInString(row[0]) != 200 || !strings.Contains(row[0], "reader:***@db") {
			t.Errorf("%s: %q", tc.column, row[0])
		}
	}
}

func TestSQLMasksRecordKeys(t *testing.T) {
	columns := []string{"KEY", "value", "LOCK_DATA", "Key_Info", "blocking_pid"}
	row := []string{"record-id-123", "diagnostic", "record-value", "decoded-key", "123"}
	maskSQLRow(columns, row, false)
	if got := strings.Join(row, "|"); got != "***|diagnostic|***|***|123" {
		t.Fatalf("unexpected masked row: %s", got)
	}
}

func TestMySQLShowOutputColumns(t *testing.T) {
	names, indexes := mysqlOutputColumns([]string{"Last_IO_Error", "Last_IO_Errno", "Slave_IO_Running"},
		"slave_io_running,Last_IO_Errno,Missing")
	if got := strings.Join(names, ","); got != "Slave_IO_Running,Last_IO_Errno" ||
		len(indexes) != 2 || indexes[0] != 2 || indexes[1] != 1 {
		t.Fatalf("columns=%v indexes=%v", names, indexes)
	}
}
