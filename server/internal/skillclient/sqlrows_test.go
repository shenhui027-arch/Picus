package skillclient

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

type fakeSQLDriver struct{}
type fakeSQLConn struct{}
type fakeSQLRows struct{ read int }

func (fakeSQLDriver) Open(string) (driver.Conn, error) { return fakeSQLConn{}, nil }
func (fakeSQLConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (fakeSQLConn) Close() error { return nil }
func (fakeSQLConn) Begin() (driver.Tx, error) { return nil, driver.ErrSkip }
func (fakeSQLConn) Query(string, []driver.Value) (driver.Rows, error) {
	return &fakeSQLRows{}, nil
}
func (*fakeSQLRows) Columns() []string { return []string{"a", "b"} }
func (*fakeSQLRows) Close() error { return nil }
func (r *fakeSQLRows) Next(dest []driver.Value) error {
	if r.read == 2 {
		return io.EOF
	}
	r.read++
	dest[0], dest[1] = []byte("值"), nil
	return nil
}

type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) { return 0, ErrOutputFull }

func init() { sql.Register("picus-skill-test", fakeSQLDriver{}) }

func TestWriteSQLRows(t *testing.T) {
	db, err := sql.Open("picus-skill-test", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		style Style
		want  string
	}{
		{StyleBatch, "a\tb\n值\tNULL\n值\tNULL\n"},
		{StyleUnalignedTuples, "值|\n值|\n"},
	} {
		rows, err := db.Query("SELECT")
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err = WriteSQLRows(&out, rows, tc.style)
		rows.Close()
		if err != nil || out.String() != tc.want {
			t.Errorf("style %d: %q %v", tc.style, out.String(), err)
		}
	}
	rows, err := db.Query("SELECT")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if err := WriteSQLRows(fullWriter{}, rows, StyleBatch); !errors.Is(err, ErrOutputFull) {
		t.Fatalf("output limit: %v", err)
	}
	if !rows.Next() {
		t.Error("writer drained subsequent rows after reaching the output limit")
	}
}

