package incidents

import "testing"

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
