package skillclient

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

func TestDockerResponseRedaction(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		switch r.URL.Path {
		case "/containers/picus/json":
			_, _ = fmt.Fprint(w, `{"State":{"Running":true},"Mounts":[{"Source":"/secret/source","Destination":"/data","RW":false}],"Config":{"Image":"alpine","Env":["PASSWORD=env-secret"],"Cmd":["cmd-secret"],"Healthcheck":{"Test":["health-secret"]}}}`)
		case "/containers/picus/logs":
			if r.URL.Query().Get("stdout") != "true" || r.URL.Query().Has("follow") {
				t.Errorf("unexpected log query %s", r.URL.RawQuery)
			}
			for _, line := range []string{"first token=log-secret\n", strings.Repeat("x", 520) + "\n", "row-limit\n"} {
				header := [8]byte{1}
				binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
				_, _ = w.Write(header[:])
				_, _ = fmt.Fprint(w, line)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()

	target := testTarget("docker", skilltool.DockerSocket)
	target.Dialer.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "unix" || address != skilltool.DockerSocket {
			t.Errorf("unexpected dial %s %s", network, address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, socket)
	}
	driver, _, _ := DriverFor("docker")
	for _, tc := range []struct {
		request         skilltool.HTTPRequest
		want, forbidden []string
	}{
		{skilltool.HTTPRequest{Path: "/containers/picus/json"}, []string{"\"Running\":true", "\"Destination\":\"/data\"", "\"Image\":\"alpine\""},
			[]string{"env-secret", "cmd-secret", "health-secret", "/secret/source"}},
		{skilltool.HTTPRequest{Path: "/containers/picus/logs", Query: map[string]string{"stdout": "true", "tail": "3"}},
			[]string{"first token=***", strings.Repeat("x", 500)}, []string{"log-secret", strings.Repeat("x", 501), "row-limit"}},
	} {
		var out strings.Builder
		if err := driver.Run(t.Context(), target, Call{Request: skilltool.Request{HTTP: &tc.request}, MaxRows: 2}, &out); err != nil {
			t.Fatal(err)
		}
		for _, value := range tc.want {
			if !strings.Contains(out.String(), value) {
				t.Errorf("missing %q in %s", value, out.String())
			}
		}
		for _, value := range tc.forbidden {
			if strings.Contains(out.String(), value) {
				t.Errorf("found forbidden %q in %s", value, out.String())
			}
		}
	}
}
