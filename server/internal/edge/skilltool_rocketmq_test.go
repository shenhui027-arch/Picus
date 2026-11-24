package edge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/skillclient"
	"picus/internal/skillops"
)

func TestRocketMQRejectsWrongNodeBeforeSendingOperation(t *testing.T) {
	type probe struct{ request, response int }
	for _, tc := range []struct {
		actual, required, operation string
		probes                      []probe
	}{
		{"namesrv", "broker", "broker_runtime", []probe{{106, 0}}},
		{"broker", "namesrv", "cluster_info", []probe{{106, 3}, {28, 0}}},
	} {
		t.Run(tc.actual, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan error, 1)
			go func() {
				defer listener.Close()
				for _, p := range tc.probes {
					conn, err := listener.Accept()
					if err != nil {
						done <- err
						return
					}
					err = func() error {
						defer conn.Close()
						if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
							return err
						}
						var lengths [2]uint32
						if err := binary.Read(conn, binary.BigEndian, &lengths); err != nil {
							return err
						}
						if lengths[1] > 1024 || lengths[0] != lengths[1]+4 {
							return fmt.Errorf("unexpected request lengths %v", lengths)
						}
						header := make([]byte, lengths[1])
						if _, err := io.ReadFull(conn, header); err != nil {
							return err
						}
						var request struct{ Code int }
						if err := json.Unmarshal(header, &request); err != nil || request.Code != p.request {
							return fmt.Errorf("expected probe %d, got %s (%v)", p.request, header, err)
						}
						reply := fmt.Sprintf(`{"code":%d,"version":475,"opaque":1,"flag":1}`, p.response)
						frame := binary.BigEndian.AppendUint32(nil, uint32(len(reply)+4))
						frame = binary.BigEndian.AppendUint32(frame, uint32(len(reply)))
						_, err := conn.Write(append(frame, reply...))
						return err
					}()
					if err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()

			for _, op := range skillops.Ops("rocketmq") {
				if op.Name != tc.operation {
					continue
				}
				runner := &skillToolRunner{}
				selected := connection{Name: "selected", Component: op.Component, Address: listener.Addr().String()}
				available := connection{Name: "available", Component: op.Component, Address: "localhost:1234"}
				runner.versions.put(available.versionKey(), skillVersion{Detected: skillclient.Detected{
					Raw: "5.3.1", Traits: map[string]string{"role": tc.required},
				}, at: time.Now()})
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				out := &cappedBuffer{limit: 4096}
				result := edgeproto.SkillToolResult{Address: selected.Address, Connection: selected.Name}
				err := runner.runNative(ctx, op.Tool(), nil, &selected, []connection{selected, available}, 4*time.Second, out, &result)
				if err != nil || result.ExitCode != 1 || result.TimedOut || result.Traits["role"] != tc.actual ||
					!strings.Contains(string(out.buf), "需要 "+tc.required+" 节点") ||
					!strings.Contains(string(out.buf), "可用 "+tc.required+" 连接：available") {
					t.Fatalf("result=%+v, output=%q, err=%v", result, out.buf, err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatalf("missing RocketMQ operation %s", tc.operation)
		})
	}
}
