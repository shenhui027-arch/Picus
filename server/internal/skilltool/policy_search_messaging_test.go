package skilltool

import (
	"maps"
	"strings"
	"testing"
)

func TestElasticsearchHTTPPolicy(t *testing.T) {
	shards := map[string]string{
		"format": "json", "bytes": "b", "s": "state",
		"h": "index,shard,prirep,state,docs,store,node,unassigned.reason,unassigned.at,unassigned.details",
	}
	for _, tc := range []struct {
		path  string
		query map[string]string
		allow bool
	}{
		{"/", nil, true},
		{"/_cat/shards/it-*", shards, true},
		{"/_cluster/settings", map[string]string{"flat_settings": "true", "filter_path": "persistent,transient"}, true},
		{"/_tasks", map[string]string{"detailed": "false", "group_by": "parents", "filter_path": "nodes.*.name,nodes.*.tasks,tasks,node_failures,task_failures"}, true},
		{"/_nodes/hot_threads", map[string]string{"threads": "5", "ignore_idle_threads": "true"}, true},
		{"/_cat/shards", nil, false},
		{"/_cat/shards/_SEARCH", shards, false},
		{"/_cat/shards/x,_doc", shards, false},
		{"/_cat/shards/it-%2F_search", shards, false},
		{"/_cat/shards/it-..", shards, false},
		{"/_cat/segments", shards, false},
		{"/_cat/count", nil, false},
		{"/_cat/fielddata", nil, false},
		{"/it-orders/_search", nil, false},
		{"/_cluster/state/metadata", nil, false},
		{"/_nodes/settings", nil, false},
		{"/_nodes/stats/http", map[string]string{"filter_path": "nodes.*.http.clients"}, false},
		{"/_cluster/settings", map[string]string{"flat_settings": "true", "filter_path": "persistent,transient", "include_defaults": "true"}, false},
		{"/_tasks", map[string]string{"detailed": "true", "group_by": "parents", "filter_path": "nodes.*.name,nodes.*.tasks,tasks,node_failures,task_failures"}, false},
		{"/_nodes/hot_threads", map[string]string{"threads": "6", "ignore_idle_threads": "true"}, false},
	} {
		if got := CheckRequest("elasticsearch", Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}}); (got == nil) != tc.allow {
			t.Errorf("path %s, query %v: allow=%t, got %v", tc.path, tc.query, tc.allow, got)
		}
	}
	for _, tc := range []struct{ key, value string }{
		{"size", "100"}, {"source", "{}"}, {"source_content_type", "application/json"},
		{"h", "index,source"}, {"s", "state:desc"}, {"bytes", "gb"}, {"format", "yaml"},
	} {
		query := maps.Clone(shards)
		query[tc.key] = tc.value
		if CheckRequest("elasticsearch", Request{HTTP: &HTTPRequest{Path: "/_cat/shards", Query: query}}) == nil {
			t.Errorf("allowed shards parameter %s=%s", tc.key, tc.value)
		}
	}
}

func TestRabbitMQHTTPPolicy(t *testing.T) {
	page := map[string]string{"page": "1", "page_size": "200", "columns": "name,messages", "sort": "messages"}
	for _, tc := range []struct {
		path  string
		query map[string]string
		allow bool
	}{
		{"/api/queues", page, true},
		{"/api/queues/@default", page, true},
		{"/api/queues/@default/q:it/bindings", nil, true},
		{"/api/queues/tenant:it/" + strings.Repeat("q", 255), nil, true},
		{"/api/nodes/rabbit@host.example", map[string]string{"memory": "true"}, true},
		{"/api/health/checks/protocol-listener/amqp-ssl", nil, true},
		{"/api/health/checks/protocol-listener/web-mqtt", nil, true},
		{"/api/health/checks/protocol-listener/amqp%2Fssl", nil, false},
		{"/api/health/checks/port-listener/65535", nil, true},
		{"/api/health/checks/certificate-expiration/365/days", nil, true},
		{"/api/health/checks/port-listener/65536", nil, false},
		{"/api/health/checks/certificate-expiration/366/days", nil, false},
		{"/api/queues", nil, false},
		{"/api/queues/%2F", page, false},
		{"/api/queues/%252F", page, false},
		{"/api/queues/%2f", page, false},
		{"/api/queues/x%2F", page, false},
		{"/api/queues/@default/../q.it", nil, false},
		{"/api/queues/@default/%2e%2e", nil, false},
		{"/api/queues/@default/q/it", nil, false},
		{"/api/queues/@default/q?it", nil, false},
		{"/api/queues/@default/q#it", nil, false},
		{"/api/queues/@default/q\nit", nil, false},
		{"/api/queues/@default/" + strings.Repeat("q", 256), nil, false},
		{"/api/nodes/rabbit@" + strings.Repeat("h", 129), nil, false},
		{"/api/nodes/@default", nil, false},
		{"/api/nodes/rabbit@@host", nil, false},
		{"/api/queues/@default/get", nil, false},
		{"/api/queues/@default/q.it/get", nil, false},
		{"/api/queues/@default/q.it/contents", nil, false},
		{"/api/queues/@default/q.it/bindings/ex/key", nil, false},
		{"/api/definitions", nil, false},
		{"/api/users/guest", nil, false},
		{"/api/permissions", nil, false},
		{"/api/topic-permissions", nil, false},
		{"/api/parameters/shovel", nil, false},
		{"/api/global-parameters", nil, false},
		{"/api/aliveness-test/%2F", nil, false},
		{"/api/healthchecks/node", nil, false},
		{"/api/connections/client", nil, false},
		{"/api/vhosts/%2F", nil, false},
	} {
		if got := CheckRequest("rabbitmq", Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}}); (got == nil) != tc.allow {
			t.Errorf("path %s, query %v: allow=%t, got %v", tc.path, tc.query, tc.allow, got)
		}
	}
	for _, tc := range []struct{ key, value string }{
		{"page", "0"}, {"page", "10001"}, {"page_size", "201"}, {"columns", ""},
		{"columns", "client_properties"}, {"columns", "peer_cert_subject"}, {"columns", "ssl_protocol"},
		{"columns", "arguments"}, {"columns", strings.Repeat("name,", 20) + "name"},
		{"sort", ""}, {"sort", "arguments"}, {"use_regex", "true"}, {"name", "q.it"},
	} {
		query := maps.Clone(page)
		query[tc.key] = tc.value
		if CheckRequest("rabbitmq", Request{HTTP: &HTTPRequest{Path: "/api/queues", Query: query}}) == nil {
			t.Errorf("allowed queues parameter %s=%s", tc.key, tc.value)
		}
	}
	filter := maps.Clone(page)
	filter["name"], filter["use_regex"] = "q.it", "false"
	if got := CheckRequest("rabbitmq", Request{HTTP: &HTTPRequest{Path: "/api/queues", Query: filter}}); got != nil {
		t.Errorf("refused fixed queue name filter: %v", got)
	}
}
