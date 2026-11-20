package incidents

import (
	"slices"
	"testing"
)

// Two containers, two process groups or two units on one machine are separate incidents; the
// same container name on two machines is too.
func TestHostScopedObjectsAreTheirOwnIncidents(t *testing.T) {
	key := func(labels map[string]string) string { return identityKey("ContainerOomKilled", labels) }
	api := key(map[string]string{"instance": "10.0.0.5:8080", "container": "api"})
	web := key(map[string]string{"instance": "10.0.0.5:8080", "container": "web"})
	elsewhere := key(map[string]string{"instance": "10.0.0.6:8080", "container": "api"})
	if api == "" || api == web || api == elsewhere {
		t.Fatalf("container keys: %q %q %q", api, web, elsewhere)
	}
	if a, b := key(map[string]string{"instance": "h:9256", "groupname": "nginx"}), key(map[string]string{"instance": "h:9256", "groupname": "java"}); a == b {
		t.Fatalf("process groups share a key: %q", a)
	}
}

func TestObjectNames(t *testing.T) {
	for _, tt := range []struct {
		name   string
		labels map[string]string
		object string
		want   []string
	}{
		{"host label", map[string]string{"host": " NODE-1 ", "hostname": "alias"}, "node-1", []string{"node-1"}},
		{"instance endpoint", map[string]string{"instance": "10.0.0.5:9100"}, "", []string{"10.0.0.5:9100", "10.0.0.5"}},
		{"pod and container", map[string]string{"pod": " ", "pod_name": "API-0", "container": "API"}, "prod/API-0", []string{"api-0", "api", "prod"}},
		{"device and short names", map[string]string{"device": "sda", "host": "ab", "service": "服务"}, "ab/服务", nil},
		{"host-scoped name", map[string]string{"container": "WEB", "host": "Node-1"}, "node-1/Web", []string{"web", "node-1"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ObjectNames(tt.labels, tt.object); !slices.Equal(got, tt.want) {
				t.Fatalf("names = %v, want %v", got, tt.want)
			}
		})
	}
}
