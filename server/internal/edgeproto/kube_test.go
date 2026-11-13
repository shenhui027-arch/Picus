package edgeproto

import (
	"net/url"
	"testing"
)

func TestKubeReadable(t *testing.T) {
	cases := []struct {
		path, query string
		want        bool
	}{
		{"/version", "", true},
		{"/api/v1/pods", "limit=250", true},
		{"/api/v1/nodes", "", true},
		{"/apis/apps/v1/deployments", "limit=250&continue=abc", true},
		{"/api/v1/namespaces/default/pods", "limit=250", true},
		{"/apis/networking.k8s.io/v1/namespaces/web/ingresses", "", true},
		{"/api/v1/namespaces/default/pods/api-0/log", "container=app&tailLines=200", true},

		{"/api/v1/secrets", "", false},
		{"/api/v1/namespaces/default/secrets", "", false},
		{"/api/v1/configmaps", "", false},
		{"/api/v1/namespaces/default/configmaps", "", false},
		{"/api/v1/namespaces/default/pods/api-0", "", false},
		{"/apis/apps/v1/namespaces/default/deployments/web", "", false},
		{"/api/v1/namespaces/default", "", false},
		{"/api/v1/namespaces/default/pods/api-0/exec", "command=sh", false},
		{"/api/v1/namespaces/default/pods/api-0/attach", "", false},
		{"/api/v1/namespaces/default/pods/api-0/portforward", "", false},
		{"/api/v1/namespaces/default/pods/api-0/proxy", "", false},
		{"/api/v1/namespaces/default/services/web/proxy", "", false},
		{"/api/v1/nodes/n1/proxy", "", false},
		{"/apis/apps/v1/namespaces/default/deployments/web/log", "", false},
		{"/api/v1/namespaces/../pods", "", false},
		{"/api/v1/namespaces/default/pods/../log", "", false},
		{"/api/v1/pods", "watch=true", false},
		{"/api/v1/pods", "watch=1", false},
		{"/api/v1/namespaces/default/pods/api-0/log", "follow=true", false},
		{"/api/v1/namespaces/default/namespaces", "", false},
		{"/apis/rbac.authorization.k8s.io/v1/clusterroles", "", false},
	}
	for _, c := range cases {
		query, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := KubeReadable(c.path, query); got != c.want {
			t.Errorf("KubeReadable(%q, %q) = %v, want %v", c.path, c.query, got, c.want)
		}
	}
}
