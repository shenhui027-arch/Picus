package edge

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// A stand-in Docker engine on a unix socket: the Edge must report what it lists, read-only, and
// say why when it reports nothing.
func TestCollectContainers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("container collection is Linux only")
	}
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes = append(writes, r.Method+" "+r.URL.Path)
		}
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"Components":[{"Name":"Engine"}]}`)
		case "/containers/json":
			fmt.Fprint(w, `[
				{"Id":"bbb","Names":["/web"],"Image":"nginx:1.27","State":"running",
				 "Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}],"Labels":{}},
				{"Id":"aaa","Names":["/k8s_app_api-1_shop_x_0"],"Image":"shop/api:2","State":"exited","Ports":[],
				 "Labels":{"io.kubernetes.container.name":"app","io.kubernetes.pod.name":"api-1","io.kubernetes.pod.namespace":"shop"}},
				{"Id":"ccc","Names":["/k8s_POD_api-1"],"Image":"pause:3.9","State":"running","Ports":[],
				 "Labels":{"io.kubernetes.docker.type":"podsandbox"}}]`)
		case "/containers/bbb/json":
			fmt.Fprint(w, `{"State":{"StartedAt":"2026-11-14T08:00:00.5Z"},"Config":{"Hostname":"Web-Frontend"}}`)
		case "/containers/aaa/json":
			fmt.Fprint(w, `{"State":{"StartedAt":"0001-01-01T00:00:00Z"},"Config":{"Hostname":"aaa"}}`)
		default:
			http.NotFound(w, r)
		}
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	collect := func(cfg ContainerConfig) edgeproto.HostObservation {
		var obs edgeproto.HostObservation
		(&collector{obs: &obs}).containers(context.Background(), cfg)
		return obs
	}

	obs := collect(ContainerConfig{Enabled: true, Socket: socket})
	if obs.Missing["containers"] != "" || len(obs.Containers) != 2 {
		t.Fatalf("missing %q, containers %+v", obs.Missing["containers"], obs.Containers)
	}
	web, app := obs.Containers[0], obs.Containers[1] // running first
	started := time.Date(2026, 11, 14, 8, 0, 0, 500_000_000, time.UTC)
	if web.Name != "web" || web.Image != "nginx:1.27" || web.State != "running" || web.Runtime != "docker" ||
		web.StartedAt == nil || !web.StartedAt.Equal(started) || web.Hostname != "web-frontend" ||
		len(web.Ports) != 1 || web.Ports[0] != (edgeproto.ContainerPort{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 8080, ContainerPort: 80}) {
		t.Errorf("web = %+v", web)
	}
	if app.Name != "app" || app.Pod != "api-1" || app.Namespace != "shop" || app.State != "exited" || app.StartedAt != nil || app.Ports == nil || app.Hostname != "" {
		t.Errorf("app = %+v", app)
	}
	if len(writes) != 0 {
		t.Errorf("the Edge sent requests that are not GET: %v", writes)
	}

	if obs := collect(ContainerConfig{}); obs.Containers != nil || obs.Missing["containers"] != edgeproto.MissingNotEnabled {
		t.Errorf("switched off: %+v", obs)
	}
	gone := collect(ContainerConfig{Enabled: true, Socket: filepath.Join(t.TempDir(), "docker.sock")})
	if gone.Containers != nil || !strings.HasPrefix(gone.Missing["containers"], edgeproto.MissingReadFailed+": ") {
		t.Errorf("unreachable socket: %+v", gone)
	}

	many := make([]edgeproto.Container, edgeproto.MaxContainers+7)
	for i := range many {
		many[i] = edgeproto.Container{ID: fmt.Sprint(i), Name: strings.Repeat("é", 200), State: "exited"}
	}
	kept, dropped := capContainers(many, edgeproto.MaxContainersBytes)
	if len(kept)+dropped != len(many) || len(kept) > edgeproto.MaxContainers || dropped < 7 || len(kept[0].Name) > edgeproto.MaxContainerString {
		t.Errorf("caps: kept %d, dropped %d, name %d bytes", len(kept), dropped, len(kept[0].Name))
	}
	// The other sections can leave the containers little or nothing of the frame.
	if kept, dropped := capContainers(many[:20], 2000); len(kept) == 0 || len(kept) >= 20 || len(kept)+dropped != 20 {
		t.Errorf("small budget: kept %d, dropped %d", len(kept), dropped)
	}
	if kept, dropped := capContainers(many[:20], 0); len(kept) != 0 || dropped != 20 {
		t.Errorf("no budget: kept %d, dropped %d", len(kept), dropped)
	}
}

func TestOwnHostname(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, c := range []struct{ hostname, machine, want string }{
		{"Cart-1", "docker-01", "cart-1"},
		{id[:12], "docker-01", ""},                 // the default
		{"docker-01", "docker-01.example.com", ""}, // on the host's network
		{"DOCKER-01.example.com", "docker-01", ""},
		{"", "docker-01", ""},
	} {
		if got := ownHostname(c.hostname, id, c.machine); got != c.want {
			t.Errorf("%q on %q: %q, want %q", c.hostname, c.machine, got, c.want)
		}
	}
}
