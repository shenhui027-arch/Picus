package skillclient

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func requireKind(t *testing.T, err error, kind Kind) {
	t.Helper()
	var classified *Error
	if !errors.As(err, &classified) || classified.Kind != kind {
		t.Fatalf("wanted error kind %s, got %v", kind, err)
	}
}

func TestDialerChecksBeforeDialing(t *testing.T) {
	ctx := context.Background()
	d := NewDialer([]string{"Broker.Example:9092", "[2001:0DB8::1]:443"}, time.Second, 0)
	var called []string
	d.dial = func(_ context.Context, _, address string) (net.Conn, error) {
		called = append(called, address)
		a, b := net.Pipe()
		t.Cleanup(func() { b.Close() })
		return a, nil
	}
	requireKind(t, func() error { _, err := d.DialContext(ctx, "tcp", "unregistered:9092"); return err }(), KindNotRegistered)
	requireKind(t, func() error { _, err := d.DialContext(ctx, "unix", "broker.example:9092"); return err }(), KindNotRegistered)
	if len(called) != 0 {
		t.Fatalf("refused addresses dialed: %v", called)
	}
	d.Learn("BROKER2.example:9092")
	for _, tc := range []struct{ address, canonical string }{
		{"BROKER.EXAMPLE:9092", "broker.example:9092"},
		{"[2001:db8:0:0:0:0:0:1]:443", "[2001:db8::1]:443"},
		{"Broker2.Example:9092", "broker2.example:9092"},
	} {
		conn, err := d.DialContext(ctx, "tcp", tc.address)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if got := called[len(called)-1]; got != tc.canonical {
			t.Errorf("dialed %q, want %q", got, tc.canonical)
		}
	}
}

func TestDialerSharesReadBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	d := NewDialer([]string{"test:1234"}, time.Second, 5)
	d.dial = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			_, _ = io.WriteString(b, "1234")
		}()
		return a, nil
	}
	a, err := d.DialContext(ctx, "tcp", "test:1234")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if data, err := io.ReadAll(a); err != nil || string(data) != "1234" {
		t.Fatalf("first read %q: %v", data, err)
	}
	b, err := d.DialContext(ctx, "tcp", "test:1234")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	data, err := io.ReadAll(b)
	requireKind(t, err, KindProtocol)
	if string(data) != "1" {
		t.Fatalf("budget let %q through", data)
	}
}

