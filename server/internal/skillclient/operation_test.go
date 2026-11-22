package skillclient

import (
	"errors"
	"slices"
	"testing"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

func catalogOp(t *testing.T, component, name string) skillops.Op {
	t.Helper()
	for _, op := range skillops.Ops(component) {
		if op.Name == name {
			return op
		}
	}
	t.Fatalf("missing catalog operation %s.%s", component, name)
	return skillops.Op{}
}

func TestSelectVariants(t *testing.T) {
	mysql := catalogOp(t, "mysql", "replica_status")
	kafka := catalogOp(t, "kafka", "quorum_status")
	for _, tc := range []struct {
		op    skillops.Op
		raw   string
		order []int
		known bool
	}{
		{mysql, "8.4.3", []int{0}, true},
		{mysql, "5.7.44", []int{2}, true},
		{mysql, "10.11.6-MariaDB", []int{1}, true},
		{mysql, "10.3.39-MariaDB", []int{2}, true},
		{kafka, "3.9 kraft", []int{0}, true},
		{kafka, "3.7 zookeeper", nil, true},
		{mysql, "", []int{0, 1, 2}, false},
		{kafka, "3.9", []int{0}, false},
	} {
		order, known := selectVariants(tc.op.Component, tc.raw, tc.op.Variants)
		if known != tc.known || !slices.Equal(order, tc.order) {
			t.Errorf("%s %q: got %v, %v; want %v, %v", tc.op.ID, tc.raw, order, known, tc.order, tc.known)
		}
	}
	site := skilltool.Operation{Name: mysql.Name, Variants: append([]skilltool.Variant{
		{Versions: ">=8.4", Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW REPLICA STATUS", Format: "table"}}},
	}, mysql.Variants...)}
	order, known := selectVariants("mysql", "8.4.3", site.Variants)
	if !known || !slices.Equal(order, []int{0}) {
		t.Fatalf("site variant was not selected first: %v, %v", order, known)
	}
}

func TestRunOperationAttempts(t *testing.T) {
	op := &skilltool.Operation{Name: "replicas", Variants: []skilltool.Variant{
		{Versions: ">=8.0.22 <10", Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW REPLICA STATUS"}}},
		{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW SLAVE STATUS"}}},
	}}
	for _, tc := range []struct {
		name, version string
		first, last   error
		want          string
		attempts      int
	}{
		{"server fallback", "", Errorf(KindServer, "syntax error"), nil, "any", 2},
		{"auth stops", "", Errorf(KindAuth, "access denied"), nil, ">=8.0.22 <10", 1},
		{"known version never falls back", "8.4.3", Errorf(KindServer, "syntax error"), nil, ">=8.0.22 <10", 1},
		{"keeps the last error", "", Errorf(KindServer, "syntax error"), Errorf(KindServer, "missing view"), "any", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			variant, attempts, err := RunOperation("mysql", tc.version, op, nil, func(call Call) error {
				if want := op.Variants[runs].Request.SQL.Statement; call.Request.SQL.Statement != want {
					t.Errorf("run %d: got %q, want %q", runs, call.Request.SQL.Statement, want)
				}
				runs++
				if runs == 1 {
					return tc.first
				}
				return tc.last
			})
			wantErr := tc.last
			if tc.attempts == 1 {
				wantErr = tc.first
			}
			if variant != tc.want || attempts != tc.attempts || runs != attempts || !errors.Is(err, wantErr) {
				t.Fatalf("got %q, attempts=%d, runs=%d, err=%v", variant, attempts, runs, err)
			}
		})
	}
}

func TestRunOperationSkipsRefusedVariant(t *testing.T) {
	op := &skilltool.Operation{Name: "processlist", Variants: []skilltool.Variant{
		{Versions: ">=8.0", Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM mysql.user"}}},
		{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW PROCESSLIST"}}},
	}}
	variant, attempts, err := RunOperation("mysql", "", op, nil, func(call Call) error {
		if call.Request.SQL.Statement != "SHOW PROCESSLIST" {
			t.Fatalf("refused request reached driver: %s", call.Request.SQL.Statement)
		}
		return nil
	})
	if err != nil || attempts != 2 || variant != "any" {
		t.Fatalf("unknown version: %q, attempts=%d, err=%v", variant, attempts, err)
	}
	_, attempts, err = RunOperation("mysql", "8.4.3", op, nil, func(Call) error {
		t.Fatal("refused request reached driver")
		return nil
	})
	var refusal *skilltool.Violation
	if attempts != 1 || !errors.As(err, &refusal) || refusal.Rule != "sql.source" {
		t.Fatalf("known version: attempts=%d, err=%v", attempts, err)
	}
}

func TestRunOperationRefusesUnboundedStatement(t *testing.T) {
	op := &skilltool.Operation{Name: "processlist", Variants: []skilltool.Variant{
		{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM information_schema.processlist"}}},
	}}
	_, _, err := RunOperation("mysql", "8.4.3", op, nil, func(Call) error {
		t.Fatal("unbounded statement reached the driver")
		return nil
	})
	var refusal *skilltool.Violation
	if !errors.As(err, &refusal) || refusal.Rule != "sql.limit" {
		t.Fatalf("missing LIMIT did not stop execution: %v", err)
	}
}
