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
		{"/api/v1/namespaces/shop/pods/web-pod-a/log", "container=app&tailLines=10&limitBytes=1000&timeout=20s", true},
		{"/version", "timeout=32s", true},
		{"/api/v1/namespaces/shop/pods", "limit=250&includeObject=Object&timeout=20s", true},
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

		// Only allowlisted query keys pass.
		{"/api/v1/pods", "limit=250&labelSelector=app%3Dweb&fieldSelector=spec.nodeName%3Dn1&resourceVersion=0&resourceVersionMatch=NotOlderThan&timeoutSeconds=10", true},
		{"/api/v1/pods", "includeObject=Object", true},
		{"/api/v1/pods", "includeObject=Everything", false},
		{"/api/v1/pods", "allowWatchBookmarks=true", false},
		{"/api/v1/pods", "watch=false", false},
		{"/api/v1/pods", "limit=1&limit=2", false},
		{"/api/v1/pods", "container=app", false},
		{"/api/v1/namespaces/default/pods/api-0/log", "previous=true&timestamps=true&sinceSeconds=60&limitBytes=1024", true},
		{"/api/v1/namespaces/default/pods/api-0/log", "limit=10", false},
		{"/api/v1/namespaces/default/pods/api-0/log", "insecureSkipTLSVerifyBackend=true", false},
		{"/version", "limit=1", false},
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

func TestKubeAcceptable(t *testing.T) {
	for accept, want := range map[string]bool{
		"":                 true,
		"application/json": true,
		KubeAcceptTable:    true,
		"application/json; v=v1; g=meta.k8s.io; as=Table":                  true,
		"application/json;as=Table;g=meta.k8s.io;v=v1, application/json":   true,
		"application/vnd.kubernetes.protobuf":                              false,
		"application/json;as=Table;g=meta.k8s.io;v=v1beta1":                false,
		"application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1": false,
		"application/json;charset=utf-8":                                   false,
		"application/json, */*":                                            false,
		"application/yaml":                                                 false,
	} {
		if got := KubeAcceptable(accept); got != want {
			t.Errorf("KubeAcceptable(%q) = %v, want %v", accept, got, want)
		}
	}
}
