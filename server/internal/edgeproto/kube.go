package edgeproto

import (
	"mime"
	"net/url"
	"strings"
)

// A cluster whose API server only answers inside its own network is read through an Edge in that
// network:
//
//	kube.get   KubeGetParams -> KubeGetResult
//
// The Edge sends one GET to the API server its owner configured (--kube-api) with the credentials
// its owner gave it; the server never chooses the address and never sends credentials. Only the
// paths KubeReadable accepts are forwarded: lists of the resources the console shows, and a pod's
// log. Nothing that writes, streams, proxies or returns a Secret can be asked for.
const MethodKubeGet = "kube.get"

// Errors the Edge answers kube.get with. KubeErrUnreachable is followed by ": " and the dialer's text.
const (
	KubeErrNotConfigured = "kube_not_configured" // the Edge was started without --kube-api
	KubeErrNotAllowed    = "kube_path_not_allowed"
	KubeErrTooLarge      = "kube_response_too_large"
	KubeErrUnreachable   = "kube_unreachable"
)

const (
	// KubeMaxBody is the most the Edge reads of one API answer.
	KubeMaxBody = 16 << 20
	// KubeMaxFrameBody is the most it sends back (after gzip): a tunnel frame holds 1 MiB and the
	// body travels as base64 inside JSON.
	KubeMaxFrameBody = 700 << 10
)

type KubeGetParams struct {
	Path   string `json:"path"`            // "/api/v1/pods"
	Query  string `json:"query,omitempty"` // encoded: "limit=200&continue=..."
	Accept string `json:"accept,omitempty"`
}

// KubeGetResult is the API server's answer, whatever its status: a 403 is an answer, not an Edge error.
type KubeGetResult struct {
	Status      int    `json:"status"`
	ContentType string `json:"content_type,omitempty"`
	Gzip        bool   `json:"gzip,omitempty"` // Body is gzip-compressed
	Body        []byte `json:"body,omitempty"`
}

// kubeLists are the collections that may be listed, by API prefix.
var kubeLists = map[string][]string{
	"/api/v1":                    {"namespaces", "nodes", "pods", "services", "events"},
	"/apis/apps/v1":              {"deployments", "statefulsets", "daemonsets", "replicasets"},
	"/apis/batch/v1":             {"jobs", "cronjobs"},
	"/apis/networking.k8s.io/v1": {"ingresses"},
}

// kubeListQuery and kubeLogQuery are the query keys a list and a log may carry; any other key
// (watch, follow, allowWatchBookmarks, ...) makes the request unreadable. A key may appear once.
var (
	kubeListQuery = map[string]bool{
		"limit": true, "continue": true, "labelSelector": true, "fieldSelector": true,
		"resourceVersion": true, "resourceVersionMatch": true, "timeoutSeconds": true, "includeObject": true, "timeout": true,
	}
	kubeLogQuery = map[string]bool{
		"container": true, "tailLines": true, "limitBytes": true, "previous": true, "timestamps": true, "sinceSeconds": true, "timeout": true,
	}
	// kubeVersionQuery: client-go adds timeout (how long the API server may take) to its raw requests,
	// so /version, the lists and the logs all accept it.
	kubeVersionQuery = map[string]bool{"timeout": true}
	// kubeIncludeObject are the values includeObject (server-side Table output) may take.
	kubeIncludeObject = map[string]bool{"Object": true, "Metadata": true, "None": true}
)

// KubeReadable reports whether a GET of path with query is one of the read-only requests the
// platform makes: /version (at most a timeout), a list of a known collection (cluster-wide or in one
// namespace) with only kubeListQuery keys, or the log of one pod with only kubeLogQuery keys.
// Watches and followed logs are refused by the allowlists: the tunnel does not stream.
func KubeReadable(path string, query url.Values) bool {
	switch kubeRequestKind(path) {
	case "version":
		return allowedQuery(query, kubeVersionQuery)
	case "list":
		return allowedQuery(query, kubeListQuery)
	case "log":
		return allowedQuery(query, kubeLogQuery)
	}
	return false
}

// allowedQuery reports whether every key of query is in allowed and appears once.
func allowedQuery(query url.Values, allowed map[string]bool) bool {
	for key, values := range query {
		if !allowed[key] || len(values) != 1 {
			return false
		}
		if key == "includeObject" && !kubeIncludeObject[values[0]] {
			return false
		}
	}
	return true
}

// KubeListResource returns the collection a list path names ("pods" for /api/v1/namespaces/x/pods),
// or "" when path is not a list KubeReadable accepts.
func KubeListResource(path string) string {
	if kubeRequestKind(path) != "list" {
		return ""
	}
	return path[strings.LastIndex(path, "/")+1:]
}

// kubeRequestKind classifies path: "version", "list", "log", or "" (not readable).
func kubeRequestKind(path string) string {
	if path == "/version" {
		return "version"
	}
	for prefix, collections := range kubeLists {
		rest, ok := strings.CutPrefix(path, prefix+"/")
		if !ok {
			continue
		}
		parts := strings.Split(rest, "/")
		for _, p := range parts {
			if p == "" || p == "." || p == ".." {
				return ""
			}
		}
		listed := func(name string) bool {
			for _, c := range collections {
				if c == name {
					return true
				}
			}
			return false
		}
		switch {
		case len(parts) == 1 && listed(parts[0]): // /api/v1/pods
			return "list"
		case len(parts) == 3 && parts[0] == "namespaces" && parts[2] != "namespaces" && parts[2] != "nodes" && listed(parts[2]):
			return "list" // /api/v1/namespaces/<ns>/pods
		case len(parts) == 5 && parts[0] == "namespaces" && prefix == "/api/v1" && parts[2] == "pods" && parts[4] == "log":
			return "log" // /api/v1/namespaces/<ns>/pods/<name>/log
		}
		return ""
	}
	return ""
}

// KubeAcceptTable is the Accept header of a server-side Table list (meta.k8s.io/v1 Table).
const KubeAcceptTable = "application/json;as=Table;g=meta.k8s.io;v=v1"

// KubeAcceptable reports whether accept is one the Edge forwards: empty (application/json is sent),
// or a comma-separated list whose every entry is application/json, either plain or with exactly the
// parameters of KubeAcceptTable (in any order, spacing and case of the type). Anything else
// (protobuf, YAML, other parameters) is refused rather than rewritten, so the platform never gets
// a shape it did not ask for.
func KubeAcceptable(accept string) bool {
	if strings.TrimSpace(accept) == "" {
		return true
	}
	for _, entry := range strings.Split(accept, ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(entry))
		if err != nil || mediaType != "application/json" {
			return false
		}
		switch len(params) {
		case 0:
		case 3:
			if params["as"] != "Table" || params["g"] != "meta.k8s.io" || params["v"] != "v1" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
