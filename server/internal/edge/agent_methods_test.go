package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

func TestActionOpFeatureRequiresStateDir(t *testing.T) {
	for _, stateDir := range []string{"", t.TempDir()} {
		a := &Agent{StateDir: stateDir}
		a.defaults()
		features := helloFeatures(a.methods)
		if !slices.Contains(features, edgeproto.FeatureAction) ||
			slices.Contains(features, edgeproto.FeatureActionOp) != (stateDir != "") {
			t.Fatalf("features with state directory %q: %v", stateDir, features)
		}
	}
}

func TestOversizedFactsWarningChangesWithContent(t *testing.T) {
	var logs bytes.Buffer
	a := &Agent{Log: slog.New(slog.NewTextHandler(&logs, nil))}
	raw := make([]byte, edgeproto.MaxFactsBytes+1)
	for i := range 4 {
		if i == 2 {
			raw[0]++ // Same size, different facts.
		}
		if a.factsFitForSend(raw, nil) {
			t.Fatal("oversized facts fit for send")
		}
	}
	const warning = "host facts exceeded limits"
	if got := strings.Count(logs.String(), warning); got != 2 {
		t.Fatalf("warnings for two distinct reports = %d", got)
	}
	if !a.factsFitForSend(raw[:edgeproto.MaxFactsBytes], nil) {
		t.Fatal("facts at the limit were dropped")
	}
	a.factsFitForSend(raw, nil)
	if got := strings.Count(logs.String(), warning); got != 3 {
		t.Fatalf("warnings after a new oversize episode = %d", got)
	}
}

// tunnelScript runs an agent with the given method table against a one-connection test server and
// calls script once the agent's opening frames (hello, facts, heartbeat) have been read.
func tunnelScript(t *testing.T, methods map[string]Method, maxInFlight int, script func(ctx context.Context, c *websocket.Conn)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	var served atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		if !served.CompareAndSwap(false, true) {
			return // the agent reconnected after the script was over
		}
		defer close(done)
		for _, want := range []string{edgeproto.TypeHello, edgeproto.TypeFacts, edgeproto.TypeHeartbeat} {
			env, ok := readEnvelope(ctx, t, c)
			if !ok || env.Type != want {
				t.Errorf("got %q, want %s", env.Type, want)
				return
			}
		}
		script(ctx, c)
	}))
	defer srv.Close()

	a := testAgent(srv.URL)
	a.methods = methods
	a.maxInFlight = maxInFlight
	runCtx, stop := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- a.Run(runCtx) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Error("script did not finish")
	}
	stop()
	if err := <-errc; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func send(ctx context.Context, t *testing.T, c *websocket.Conn, id, method string, params any) {
	t.Helper()
	raw, _ := json.Marshal(params)
	frame, _ := edgeproto.Encode(edgeproto.TypeRequest, id, edgeproto.Request{Method: method, Params: raw})
	if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Errorf("write %s: %v", id, err)
	}
}

// readUntil reads frames until stop returns true, collecting responses by request id and counting
// heartbeats.
func readUntil(ctx context.Context, t *testing.T, c *websocket.Conn, responses map[string]edgeproto.Response, heartbeats *int, stop func() bool) {
	t.Helper()
	for !stop() {
		env, ok := readEnvelope(ctx, t, c)
		if !ok {
			return
		}
		switch env.Type {
		case edgeproto.TypeHeartbeat:
			*heartbeats++
		case edgeproto.TypeResponse:
			var r edgeproto.Response
			_ = json.Unmarshal(env.Payload, &r)
			responses[env.ID] = r
		}
	}
}

func TestSlowRequestDoesNotBlockOthersOrHeartbeats(t *testing.T) {
	release := make(chan struct{})
	methods := map[string]Method{
		"slow": func(ctx context.Context, _ json.RawMessage) (any, error) {
			select {
			case <-release:
				return map[string]string{"done": "slow"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		"fast": func(_ context.Context, p json.RawMessage) (any, error) {
			return map[string]json.RawMessage{"echo": p}, nil
		},
	}
	tunnelScript(t, methods, 8, func(ctx context.Context, c *websocket.Conn) {
		responses := map[string]edgeproto.Response{}
		heartbeats := 0
		send(ctx, t, c, "r1", "slow", nil)
		send(ctx, t, c, "r2", "fast", map[string]int{"n": 7})

		// While r1 is stuck, r2 is answered and heartbeats keep coming (the agent's ping needs
		// the read loop alive on the Edge side, and ours here to pong).
		readUntil(ctx, t, c, responses, &heartbeats, func() bool {
			_, got2 := responses["r2"]
			return got2 && heartbeats >= 3
		})
		if _, ok := responses["r1"]; ok {
			t.Error("slow request answered before it was released")
		}
		if r := responses["r2"]; r.Error != "" || string(r.Result) != `{"echo":{"n":7}}` {
			t.Errorf("fast response = %+v", r)
		}

		close(release)
		readUntil(ctx, t, c, responses, &heartbeats, func() bool { _, ok := responses["r1"]; return ok })
		if r := responses["r1"]; r.Error != "" || string(r.Result) != `{"done":"slow"}` {
			t.Errorf("slow response = %+v", r)
		}
	})
}

func TestBusyWhenTooManyInFlight(t *testing.T) {
	release := make(chan struct{})
	methods := map[string]Method{
		"slow": func(ctx context.Context, _ json.RawMessage) (any, error) {
			select {
			case <-release:
				return struct{}{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	tunnelScript(t, methods, 2, func(ctx context.Context, c *websocket.Conn) {
		responses := map[string]edgeproto.Response{}
		hb := 0
		for _, id := range []string{"a", "b", "c"} {
			send(ctx, t, c, id, "slow", nil)
		}
		readUntil(ctx, t, c, responses, &hb, func() bool { _, ok := responses["c"]; return ok })
		if r := responses["c"]; r.Error != "busy" {
			t.Errorf("third request = %+v, want the busy error", r)
		}
		if len(responses) != 1 {
			t.Errorf("the first two should still be running: %+v", responses)
		}
		close(release)
		readUntil(ctx, t, c, responses, &hb, func() bool { return len(responses) == 3 })
		if responses["a"].Error != "" || responses["b"].Error != "" {
			t.Errorf("accepted requests failed: %+v", responses)
		}
		// A slot is free again.
		send(ctx, t, c, "d", "slow", nil)
		readUntil(ctx, t, c, responses, &hb, func() bool { _, ok := responses["d"]; return ok })
		if responses["d"].Error != "" {
			t.Errorf("request after the load cleared = %+v", responses["d"])
		}
	})
}

func TestMethodErrorsAndUnknownMethods(t *testing.T) {
	methods := map[string]Method{
		"fail": func(context.Context, json.RawMessage) (any, error) {
			return nil, errors.New("读取失败：设备不可达")
		},
	}
	tunnelScript(t, methods, 8, func(ctx context.Context, c *websocket.Conn) {
		responses := map[string]edgeproto.Response{}
		hb := 0
		send(ctx, t, c, "a", "fail", nil)
		send(ctx, t, c, "b", "ping", nil)
		readUntil(ctx, t, c, responses, &hb, func() bool { return len(responses) == 2 })
		if responses["a"].Error != "读取失败：设备不可达" {
			t.Errorf("fail = %+v", responses["a"])
		}
		// The injected table replaces the default one: ping is unknown unless it is added.
		if r := responses["b"]; r.Code != edgeproto.CodeUnimplemented {
			t.Errorf("ping = %+v", r)
		}
		// A stream frame of a type this Edge does not know is answered at once, not left to time out.
		frame, _ := edgeproto.Encode("probe.open", "s1", struct{}{})
		if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
		for {
			env, ok := readEnvelope(ctx, t, c)
			if !ok {
				return
			}
			if env.Type == edgeproto.TypeError {
				var e edgeproto.Error
				if json.Unmarshal(env.Payload, &e) != nil || env.ID != "s1" || e.Ref != "probe.open" || e.Code != edgeproto.CodeUnimplemented {
					t.Errorf("error frame = %+v %s", env, env.Payload)
				}
				return
			}
		}
	})
}

// The hello declares a feature only when the Edge has all of its methods.
func TestHelloFeatures(t *testing.T) {
	got := helloFeatures(map[string]Method{edgeproto.MethodSNMPProbe: nil, edgeproto.MethodKubeGet: snmpWalkProfile})
	if want := []string{edgeproto.FeatureKube, edgeproto.FeatureTerminal, edgeproto.FeatureFile}; !slices.Equal(got, want) {
		t.Errorf("features = %v, want %v", got, want)
	}
	if got := helloFeatures(DefaultMethods()); slices.Contains(got, edgeproto.FeatureAction) || !slices.Contains(got, edgeproto.FeatureSNMP) {
		t.Errorf("default methods: %v", got)
	}
}

func TestRequestContextEndsWithTheTunnel(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	methods := map[string]Method{
		"wait": func(ctx context.Context, _ json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}
	tunnelScript(t, methods, 8, func(ctx context.Context, c *websocket.Conn) {
		send(ctx, t, c, "w", "wait", nil)
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Error("request never started")
			return
		}
		c.CloseNow() // the tunnel drops while the request is in flight
		select {
		case <-cancelled:
		case <-time.After(5 * time.Second):
			t.Error("in-flight request was not cancelled when the tunnel dropped")
		}
	})
}
